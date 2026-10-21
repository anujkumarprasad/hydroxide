#!/usr/bin/env python3
import sys
import time
import imaplib
import email

IMAP_HOST = "127.0.0.1"
IMAP_PORT = 1143
USERNAME = "username"

def watch_inbox(password):
    print(f"[*] Connecting to Hydroxide IMAP ({IMAP_HOST}:{IMAP_PORT})...")
    mail = imaplib.IMAP4(IMAP_HOST, IMAP_PORT)
    mail.login(USERNAME, password)
    mail.select("INBOX")
    
    res, data = mail.search(None, "ALL")
    initial_ids = set(data[0].split())
    print(f"[✓] Connected! Current INBOX count: {len(initial_ids)}")
    print("[*] Waiting for incoming email... (Send an email now from your phone/other account)")
    
    last_ids = initial_ids
    try:
        while True:
            time.sleep(4)
            # Re-select or check status to trigger Hydroxide sync
            mail.select("INBOX")
            res, data = mail.search(None, "ALL")
            current_ids = set(data[0].split())
            
            new_ids = current_ids - last_ids
            if new_ids:
                for msg_id in sorted(new_ids, key=lambda x: int(x)):
                    res, msg_data = mail.fetch(msg_id, "(RFC822)")
                    if res == "OK" and msg_data[0]:
                        msg = email.message_from_bytes(msg_data[0][1])
                        print("\n" + "="*50)
                        print("🎉 NEW EMAIL RECEIVED!")
                        print("="*50)
                        print(f"From:    {msg.get('From')}")
                        print(f"Subject: {msg.get('Subject')}")
                        print(f"Date:    {msg.get('Date')}")
                        
                        # Body preview
                        snippet = ""
                        if msg.is_multipart():
                            for part in msg.walk():
                                if part.get_content_type() in ("text/plain", "text/html"):
                                    payload = part.get_payload(decode=True)
                                    if payload:
                                        snippet = payload.decode(errors="ignore")[:200]
                                        break
                        else:
                            payload = msg.get_payload(decode=True)
                            if payload:
                                snippet = payload.decode(errors="ignore")[:200]
                        print(f"Body:    {snippet.strip()}")
                        print("="*50 + "\n")
                last_ids = current_ids
    except KeyboardInterrupt:
        print("\nStopping watcher.")
    finally:
        mail.logout()

if __name__ == "__main__":
    import os, getpass
    if len(sys.argv) > 1:
        pwd = sys.argv[1]
    elif os.environ.get("BRIDGE_PASS"):
        pwd = os.environ.get("BRIDGE_PASS")
    else:
        pwd = getpass.getpass("Enter Bridge Password: ")
    watch_inbox(pwd)
