package main

import (
	"errors"
	"strings"
	"time"

	"github.com/emersion/go-imap"
	imapserver "github.com/emersion/go-imap/server"

	"github.com/emersion/hydroxide/metrics"
)

type inboxMetrics struct{}

func (inboxMetrics) Capabilities(imapserver.Conn) []string { return nil }

func (inboxMetrics) Command(name string) imapserver.HandlerFactory {
	switch name {
	case "SELECT", "EXAMINE":
		return func() imapserver.Handler {
			h := new(timedSelect)
			h.ReadOnly = name == "EXAMINE"
			return h
		}
	}
	return nil
}

type timedSelect struct{ imapserver.Select }

func (h *timedSelect) Handle(c imapserver.Conn) error {
	start := time.Now()
	err := h.Select.Handle(c)
	if strings.EqualFold(h.Mailbox, imap.InboxName) {
		var status *imap.ErrStatusResp
		ok := err == nil || (errors.As(err, &status) && status.Resp != nil && status.Resp.Type == imap.StatusRespOk)
		metrics.InboxOpen.Observe(start, !ok)
	}
	return err
}
