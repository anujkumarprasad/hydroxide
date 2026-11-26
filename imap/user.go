package imap

import (
	"errors"
	"log"
	"strings"
	"sync"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/emersion/go-imap"
	imapbackend "github.com/emersion/go-imap/backend"
	"github.com/emersion/hydroxide/events"
	"github.com/emersion/hydroxide/imap/database"
	"github.com/emersion/hydroxide/protonmail"
)

var systemMailboxes = []struct {
	name  string
	label string
	attrs []string
}{
	{imap.InboxName, protonmail.LabelInbox, nil},
	{"All Mail", protonmail.LabelAllMail, []string{imap.AllAttr}},
	{"Archive", protonmail.LabelArchive, []string{imap.ArchiveAttr}},
	{"Drafts", protonmail.LabelDraft, []string{imap.DraftsAttr}},
	{"Starred", protonmail.LabelStarred, []string{imap.FlaggedAttr}},
	{"Spam", protonmail.LabelSpam, []string{imap.JunkAttr}},
	{"Sent", protonmail.LabelSent, []string{imap.SentAttr}},
	{"Trash", protonmail.LabelTrash, []string{imap.TrashAttr}},
}

var systemFlags = []struct {
	name  string
	label string
}{
	{imap.FlaggedFlag, protonmail.LabelStarred},
	{imap.DraftFlag, protonmail.LabelDraft},
}

type user struct {
	username    string
	backend     *backend
	c           *protonmail.Client
	u           *protonmail.User
	privateKeys openpgp.EntityList
	addrs       []*protonmail.Address

	db             *database.User
	eventsReceiver *events.Receiver

	done      chan struct{}
	eventSent chan struct{}

	sync.Mutex // protects everything below

	numClients int
	mailboxes  map[string]*mailbox // indexed by label ID
	flags      map[string]string   // indexed by label ID

	msgCacheLock sync.Mutex
	msgCache     map[string]*protonmail.Message
}

func (u *user) getMessage(apiID string) (*protonmail.Message, error) {
	u.msgCacheLock.Lock()
	if msg, ok := u.msgCache[apiID]; ok && msg.Body != "" {
		u.msgCacheLock.Unlock()
		return msg, nil
	}
	u.msgCacheLock.Unlock()

	msg, err := u.c.GetMessage(apiID)
	if err != nil {
		return nil, err
	}

	u.msgCacheLock.Lock()
	if u.msgCache == nil {
		u.msgCache = make(map[string]*protonmail.Message)
	}
	if len(u.msgCache) > 500 {
		for k := range u.msgCache {
			delete(u.msgCache, k)
			if len(u.msgCache) <= 250 {
				break
			}
		}
	}
	u.msgCache[apiID] = msg
	u.msgCacheLock.Unlock()

	return msg, nil
}

func getUser(be *backend, username string, c *protonmail.Client, privateKeys openpgp.EntityList) (*user, error) {
	unlock := be.lockUser(username)
	defer unlock()
	be.Lock()
	u := be.users[username]
	be.Unlock()

	if u != nil {
		if u.c != c {
			return nil, errors.New("previous login is disconnecting; try again")
		}
		u.Lock()
		u.numClients++
		u.Unlock()
		return u, nil
	} else {
		u, err := newUser(be, username, c, privateKeys)
		if err != nil {
			return nil, err
		}

		be.Lock()
		be.users[username] = u
		be.Unlock()
		return u, nil
	}
}

func newUser(be *backend, username string, c *protonmail.Client, privateKeys openpgp.EntityList) (*user, error) {
	u, err := c.GetCurrentUser()
	if err != nil {
		return nil, err
	}

	addrs, err := c.ListAddresses()
	if err != nil {
		return nil, err
	}

	uu := &user{
		username:    username,
		backend:     be,
		c:           c,
		u:           u,
		privateKeys: privateKeys,
		addrs:       addrs,
		eventSent:   make(chan struct{}),
		numClients:  1,
	}

	db, err := database.Open(u.Name + ".db")
	if err != nil {
		return nil, err
	}
	uu.db = db

	if err := uu.initMailboxes(); err != nil {
		_ = db.Close()
		return nil, err
	}

	done := make(chan struct{})
	uu.done = done
	ch := make(chan *protonmail.Event)
	go uu.receiveEvents(be.updates, ch)
	uu.eventsReceiver = be.eventsManager.Register(c, ch, done)

	log.Printf("User %q logged in via IMAP", u.Name)
	return uu, nil
}

func labelNameToFlag(s string) string {
	var sb strings.Builder
	var lastValid bool
	for _, r := range s {
		// See atom-specials in RFC 3501
		var valid bool
		switch r {
		case '(', ')', '{':
		case ' ', '\t': // SP
		case '%', '*': // list-wildcards
		case '"', '\\': // quoted-specials
		case ']': // resp-specials
		default:
			valid = r <= '~' && r > 31
		}
		if !valid {
			if !lastValid {
				continue
			}
			r = '_'
		}
		sb.WriteRune(r)
		lastValid = valid
	}
	return sb.String()
}

func (u *user) initMailboxes() error {
	u.Lock()
	defer u.Unlock()

	u.mailboxes = make(map[string]*mailbox)
	for _, data := range systemMailboxes {
		var err error
		u.mailboxes[data.label], err = newMailbox(data.name, data.label, data.attrs, u)
		if err != nil {
			return err
		}
		_ = u.db.SetSubscribed(data.name, true)
	}

	u.flags = make(map[string]string)
	for _, data := range systemFlags {
		u.flags[data.label] = data.name
	}

	labels, err := u.c.ListLabels()
	if err != nil {
		return err
	}

	for _, label := range labels {
		if label.Exclusive == 1 {
			if _, ok := u.mailboxes[label.ID]; ok {
				continue
			}

			u.mailboxes[label.ID], err = newMailbox(label.Name, label.ID, nil, u)
			if err != nil {
				return err
			}
		} else {
			if _, ok := u.flags[label.ID]; ok {
				continue
			}

			u.flags[label.ID] = labelNameToFlag(label.Name)
		}
	}

	counts, err := u.c.CountMessages("")
	if err != nil {
		return err
	}

	for _, count := range counts {
		if mbox, ok := u.mailboxes[count.LabelID]; ok {
			mbox.total = count.Total
			mbox.unread = count.Unread
		}
	}

	return nil
}

func (u *user) Username() string {
	return u.username
}

func isSystemLabel(labelID string) bool {
	for _, data := range systemMailboxes {
		if data.label == labelID {
			return true
		}
	}
	return false
}

func (u *user) ListMailboxes(subscribed bool) ([]imapbackend.Mailbox, error) {
	u.Lock()
	defer u.Unlock()

	hasSubs, _ := u.db.HasSubscriptions()

	list := make([]imapbackend.Mailbox, 0, len(u.mailboxes))
	for _, mbox := range u.mailboxes {
		if subscribed && hasSubs && !isSystemLabel(mbox.label) {
			isSub, err := u.db.IsSubscribed(mbox.name)
			if err == nil && !isSub {
				continue
			}
		}
		list = append(list, mbox)
	}
	return list, nil
}

func (u *user) getMailboxByLabel(labelID string) *mailbox {
	u.Lock()
	defer u.Unlock()
	return u.mailboxes[labelID]
}

func (u *user) getMailboxUnlocked(name string) *mailbox {
	for _, mbox := range u.mailboxes {
		if mbox.name == name {
			return mbox
		}
	}
	return nil
}

func (u *user) getMailbox(name string) *mailbox {
	u.Lock()
	defer u.Unlock()
	return u.getMailboxUnlocked(name)
}

func (u *user) GetMailbox(name string) (imapbackend.Mailbox, error) {
	mbox := u.getMailbox(name)
	if mbox == nil {
		return nil, imapbackend.ErrNoSuchMailbox
	}
	return mbox, nil
}

func (u *user) getFlag(name string) string {
	u.Lock()
	defer u.Unlock()

	for label, flag := range u.flags {
		if flag == name {
			return label
		}
	}
	return ""
}

func (u *user) CreateMailbox(name string) error {
	u.Lock()
	for _, m := range u.mailboxes {
		if strings.EqualFold(m.name, name) {
			u.Unlock()
			return errors.New("mailbox already exists")
		}
	}
	client := u.c
	u.Unlock()

	created, err := client.CreateLabel(&protonmail.Label{
		Name:      name,
		Color:     "#7272a7",
		Display:   1,
		Type:      protonmail.LabelMessage,
		Exclusive: 1, // 1 = folder in ProtonMail
	})
	if err != nil {
		return err
	}

	u.Lock()
	defer u.Unlock()
	mbox, err := newMailbox(created.Name, created.ID, nil, u)
	if err != nil {
		return err
	}
	u.mailboxes[created.ID] = mbox
	_ = u.db.SetSubscribed(created.Name, true)
	return nil
}

func (u *user) DeleteMailbox(name string) error {
	u.Lock()
	mbox := u.getMailboxUnlocked(name)
	if mbox == nil {
		u.Unlock()
		return imapbackend.ErrNoSuchMailbox
	}
	if isSystemLabel(mbox.label) {
		u.Unlock()
		return errors.New("cannot delete system mailbox")
	}
	labelID := mbox.label
	client := u.c
	u.Unlock()

	if err := client.DeleteLabel(labelID); err != nil {
		return err
	}

	u.Lock()
	defer u.Unlock()
	delete(u.mailboxes, labelID)
	_ = u.db.SetSubscribed(name, false)
	_ = u.db.DeleteMailboxBucket(labelID)
	return nil
}

func (u *user) RenameMailbox(existingName, newName string) error {
	u.Lock()
	mbox := u.getMailboxUnlocked(existingName)
	if mbox == nil {
		u.Unlock()
		return imapbackend.ErrNoSuchMailbox
	}
	if isSystemLabel(mbox.label) {
		u.Unlock()
		return errors.New("cannot rename system mailbox")
	}
	for _, m := range u.mailboxes {
		if strings.EqualFold(m.name, newName) {
			u.Unlock()
			return errors.New("a mailbox with the new name already exists")
		}
	}
	labelID := mbox.label
	client := u.c
	u.Unlock()

	updated, err := client.UpdateLabel(labelID, &protonmail.Label{
		Name: newName,
	})
	if err != nil {
		return err
	}

	u.Lock()
	defer u.Unlock()
	isSub, _ := u.db.IsSubscribed(existingName)
	_ = u.db.SetSubscribed(existingName, false)
	if isSub {
		_ = u.db.SetSubscribed(updated.Name, true)
	}
	mbox.name = updated.Name
	return nil
}

func (u *user) Logout() error {
	unlock := u.backend.lockUser(u.username)
	defer unlock()
	u.Lock()
	defer u.Unlock()

	if u.numClients <= 0 {
		panic("unreachable")
	}
	u.numClients--
	if u.numClients > 0 {
		return nil
	}

	u.backend.Lock()
	delete(u.backend.users, u.username)
	u.backend.Unlock()

	close(u.done)

	if err := u.db.Close(); err != nil {
		return err
	}

	log.Printf("User %q logged out via IMAP", u.u.Name)
	return nil
}

func (u *user) poll() {
	u.eventsReceiver.Poll()
	select {
	case <-u.eventSent:
	case <-u.done:
	case <-u.c.Context.Done():
	}
}

func (u *user) receiveEvents(updates chan<- imapbackend.Update, events <-chan *protonmail.Event) {
	for event := range events {
		select {
		case <-u.done:
			return
		default:
		}
		var eventUpdates []imapbackend.Update

		if event.Refresh&protonmail.EventRefreshMail != 0 {
			log.Println("Reinitializing the whole IMAP database")

			u.Lock()
			for _, mbox := range u.mailboxes {
				if err := mbox.reset(); err != nil {
					log.Printf("cannot reset mailbox %s: %v", mbox.name, err)
				}
			}
			u.Unlock()

			if err := u.db.ResetMessages(); err != nil {
				log.Printf("cannot reset user: %v", err)
			}

			if err := u.initMailboxes(); err != nil {
				log.Printf("cannot reinitialize mailboxes: %v", err)
			}
		} else {
			for _, eventMessage := range event.Messages {
				switch eventMessage.Action {
				case protonmail.EventCreate:
					log.Println("Received create event for message", eventMessage.ID)
					seqNums, err := u.db.CreateMessage(eventMessage.Created)
					if err != nil {
						log.Printf("cannot handle create event for message %s: cannot create message in local DB: %v", eventMessage.ID, err)
						break
					}

					// TODO: what if the message was already in the local DB?
					for labelID, seqNum := range seqNums {
						if mbox := u.getMailboxByLabel(labelID); mbox != nil {
							update := new(imapbackend.MailboxUpdate)
							update.Update = imapbackend.NewUpdate(u.Username(), mbox.name)
							update.MailboxStatus = imap.NewMailboxStatus(mbox.name, []imap.StatusItem{imap.StatusMessages})
							update.MailboxStatus.Messages = seqNum
							eventUpdates = append(eventUpdates, update)
						}
					}
				case protonmail.EventUpdate, protonmail.EventUpdateFlags:
					log.Println("Received update event for message", eventMessage.ID)
					createdSeqNums, deletedSeqNums, err := u.db.UpdateMessage(eventMessage.ID, eventMessage.Updated)
					if err != nil {
						log.Printf("cannot handle update event for message %s: cannot update message in local DB: %v", eventMessage.ID, err)
						break
					}

					for labelID, seqNum := range createdSeqNums {
						if mbox := u.getMailboxByLabel(labelID); mbox != nil {
							update := new(imapbackend.MailboxUpdate)
							update.Update = imapbackend.NewUpdate(u.Username(), mbox.name)
							update.MailboxStatus = imap.NewMailboxStatus(mbox.name, []imap.StatusItem{imap.StatusMessages})
							update.MailboxStatus.Messages = seqNum
							eventUpdates = append(eventUpdates, update)
						}
					}
					for labelID, seqNum := range deletedSeqNums {
						if mbox := u.getMailboxByLabel(labelID); mbox != nil {
							update := new(imapbackend.ExpungeUpdate)
							update.Update = imapbackend.NewUpdate(u.Username(), mbox.name)
							update.SeqNum = seqNum
							eventUpdates = append(eventUpdates, update)
						}
					}

					// Send message updates
					msg, err := u.db.Message(eventMessage.ID)
					if err != nil {
						log.Printf("cannot handle update event for message %s: cannot get updated message from local DB: %v", eventMessage.ID, err)
						break
					}
					for _, labelID := range msg.LabelIDs {
						if _, created := createdSeqNums[labelID]; created {
							// This message has been added to the label's mailbox
							// No need to send a message update
							continue
						}

						if mbox := u.getMailboxByLabel(labelID); mbox != nil {
							seqNum, _, err := mbox.db.FromApiID(eventMessage.ID)
							if err != nil {
								log.Printf("cannot handle update event for message %s: cannot get message sequence number in %s: %v", eventMessage.ID, mbox.name, err)
								continue
							}

							update := new(imapbackend.MessageUpdate)
							update.Update = imapbackend.NewUpdate(u.Username(), mbox.name)
							update.Message = imap.NewMessage(seqNum, []imap.FetchItem{imap.FetchFlags})
							update.Message.Flags = mbox.fetchFlags(msg)
							eventUpdates = append(eventUpdates, update)
						}
					}
				case protonmail.EventDelete:
					log.Println("Received delete event for message", eventMessage.ID)
					seqNums, err := u.db.DeleteMessage(eventMessage.ID)
					if err != nil {
						log.Printf("cannot handle delete event for message %s: cannot delete message from local DB: %v", eventMessage.ID, err)
						break
					}

					for labelID, seqNum := range seqNums {
						if mbox := u.getMailboxByLabel(labelID); mbox != nil {
							update := new(imapbackend.ExpungeUpdate)
							update.Update = imapbackend.NewUpdate(u.Username(), mbox.name)
							update.SeqNum = seqNum
							eventUpdates = append(eventUpdates, update)
						}
					}
				}
			}

			u.Lock()
			for _, count := range event.MessageCounts {
				if mbox, ok := u.mailboxes[count.LabelID]; ok {
					mbox.total = count.Total
					mbox.unread = count.Unread
				}
			}
			u.Unlock()
		}

		for _, update := range eventUpdates {
			select {
			case updates <- update:
			case <-u.done:
				return
			}
		}
		go func() {
			for _, update := range eventUpdates {
				select {
				case <-update.Done():
				case <-u.done:
					return
				}
			}

			select {
			case u.eventSent <- struct{}{}:
			default:
			}
		}()
	}
}
