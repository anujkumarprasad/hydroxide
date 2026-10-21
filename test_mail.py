#!/usr/bin/env python3
import sys
import time
import hashlib
import imaplib
import smtplib
from email.mime.text import MIMEText
from email.mime.multipart import MIMEMultipart
from email.mime.application import MIMEApplication
import email

IMAP_HOST = "127.0.0.1"
IMAP_PORT = 1143
SMTP_HOST = "127.0.0.1"
SMTP_PORT = 1025
USERNAME = "username"

results = []

def record(test_name, passed, latency_ms=0, details=""):
    results.append({
        "name": test_name,
        "passed": passed,
        "latency_ms": latency_ms,
        "details": details
    })
    status = "\033[92m[✓ PASS]\033[0m" if passed else "\033[91m[✗ FAIL]\033[0m"
    lat_str = f"({latency_ms}ms)" if latency_ms > 0 else ""
    det_str = f" - {details}" if details else ""
    print(f" {status} {test_name} {lat_str}{det_str}")

def log_header(title):
    print("\n" + "\033[94m" + "="*60 + "\033[0m")
    print(f"\033[1m  {title}\033[0m")
    print("\033[94m" + "="*60 + "\033[0m\n")

def run_comprehensive_suite(password, dest_email=None):
    log_header("🚀 HYDROXIDE COMPREHENSIVE CLI TEST SUITE")

    # ----------------------------------------------------
    # 1. IMAP Connect & Login
    # ----------------------------------------------------
    print("▶ 1. IMAP Connection & Authentication")
    mail = None
    try:
        t0 = time.time()
        mail = imaplib.IMAP4(IMAP_HOST, IMAP_PORT)
        res, data = mail.login(USERNAME, password)
        dur = round((time.time() - t0) * 1000, 1)
        if res == "OK":
            record("IMAP Authentication", True, dur, "Logged in as " + USERNAME)
        else:
            record("IMAP Authentication", False, dur, str(data))
            return
    except Exception as e:
        record("IMAP Authentication", False, 0, str(e))
        return

    # ----------------------------------------------------
    # 2. Mailbox Discovery
    # ----------------------------------------------------
    print("\n▶ 2. Mailbox Discovery & System Labels")
    try:
        t0 = time.time()
        res, mailboxes = mail.list()
        dur = round((time.time() - t0) * 1000, 1)
        if res == "OK":
            mb_names = [m.decode().split(' "/" ')[-1].replace('"', '') for m in mailboxes]
            record("List Mailboxes", True, dur, f"{len(mb_names)} folders: {', '.join(mb_names[:5])}...")
        else:
            record("List Mailboxes", False, dur, str(mailboxes))
    except Exception as e:
        record("List Mailboxes", False, 0, str(e))

    # ----------------------------------------------------
    # 3. Folder Lifecycle (Create, Rename, Subscribe, Delete)
    # ----------------------------------------------------
    print("\n▶ 3. Folder Lifecycle Management")
    ts = int(time.time())
    folder_a = f"Test_{ts}"
    folder_b = f"Test_Renamed_{ts}"

    # Create
    try:
        t0 = time.time()
        res, data = mail.create(folder_a)
        dur = round((time.time() - t0) * 1000, 1)
        record("Create Folder", res == "OK", dur, f"Folder '{folder_a}'")
    except Exception as e:
        record("Create Folder", False, 0, str(e))

    # Subscribe
    try:
        t0 = time.time()
        res, _ = mail.subscribe(folder_a)
        dur = round((time.time() - t0) * 1000, 1)
        record("Subscribe Folder", res == "OK", dur, f"Folder '{folder_a}'")
    except Exception as e:
        record("Subscribe Folder", False, 0, str(e))

    # Rename
    try:
        t0 = time.time()
        res, _ = mail.rename(folder_a, folder_b)
        dur = round((time.time() - t0) * 1000, 1)
        record("Rename Folder", res == "OK", dur, f"'{folder_a}' -> '{folder_b}'")
        target_del = folder_b if res == "OK" else folder_a
    except Exception as e:
        record("Rename Folder", False, 0, str(e))
        target_del = folder_a

    # Delete
    try:
        t0 = time.time()
        res, _ = mail.delete(target_del)
        dur = round((time.time() - t0) * 1000, 1)
        record("Delete Folder", res == "OK", dur, f"Deleted '{target_del}'")
    except Exception as e:
        record("Delete Folder", False, 0, str(e))

    # ----------------------------------------------------
    # 4. Message Append with Attachment (CLI Client Mode)
    # ----------------------------------------------------
    print("\n▶ 4. Message Append & Attachment Upload")
    raw_attachment_content = b"HYDRX-ATTACHMENT-CONTENT-VERIFICATION-DATA-1234567890\n" * 20
    expected_sha256 = hashlib.sha256(raw_attachment_content).hexdigest()
    attachment_filename = f"report_{ts}.dat"

    msg = MIMEMultipart()
    msg["From"] = f"{USERNAME}@protonmail.com"
    msg["To"] = f"{USERNAME}@protonmail.com"
    msg["Subject"] = f"Hydroxide CLI Test Message {ts}"
    msg["Date"] = email.utils.formatdate(localtime=True)
    msg.attach(MIMEText("This is an automated test message containing a binary attachment.", "plain"))

    part = MIMEApplication(raw_attachment_content, Name=attachment_filename)
    part["Content-Disposition"] = f'attachment; filename="{attachment_filename}"'
    msg.attach(part)
    raw_msg_bytes = msg.as_bytes()

    appended = False
    try:
        t0 = time.time()
        # Append to Drafts
        res, data = mail.append("Drafts", "", imaplib.Time2Internaldate(time.time()), raw_msg_bytes)
        dur = round((time.time() - t0) * 1000, 1)
        if res == "OK":
            record("Append Message with Attachment", True, dur, f"Appended {len(raw_msg_bytes)} bytes to Drafts")
            appended = True
        else:
            record("Append Message with Attachment", False, dur, str(data))
    except Exception as e:
        record("Append Message with Attachment", False, 0, str(e))

    # ----------------------------------------------------
    # 5. Message Fetch, Body Structure & Attachment Download
    # ----------------------------------------------------
    print("\n▶ 5. Attachment Download & Checksum Verification")
    if appended:
        try:
            mail.select("Drafts")
            res, data = mail.search(None, f'SUBJECT "Hydroxide CLI Test Message {ts}"')
            msg_ids = data[0].split()
            if msg_ids:
                target_id = msg_ids[-1]
                t0 = time.time()
                res, fetch_data = mail.fetch(target_id, "(RFC822)")
                dur = round((time.time() - t0) * 1000, 1)
                
                downloaded_attachment = None
                if res == "OK" and fetch_data[0]:
                    parsed = email.message_from_bytes(fetch_data[0][1])
                    for p in parsed.walk():
                        if p.get_filename() == attachment_filename:
                            downloaded_attachment = p.get_payload(decode=True)
                            break
                    
                    if downloaded_attachment:
                        actual_sha256 = hashlib.sha256(downloaded_attachment).hexdigest()
                        if actual_sha256 == expected_sha256:
                            record("Download Attachment & Verify Integrity", True, dur,
                                   f"SHA256 Match: {actual_sha256[:12]}... ({len(downloaded_attachment)} bytes)")
                        else:
                            record("Download Attachment & Verify Integrity", False, dur,
                                   f"SHA256 mismatch! exp={expected_sha256[:8]} got={actual_sha256[:8]}")
                    else:
                        record("Download Attachment & Verify Integrity", False, dur, "Attachment part not found in MIME structure")
                else:
                    record("Download Attachment & Verify Integrity", False, dur, "Fetch failed: " + str(fetch_data))
            else:
                record("Download Attachment & Verify Integrity", False, 0, "Could not find appended message in Drafts")
        except Exception as e:
            record("Download Attachment & Verify Integrity", False, 0, str(e))

    # ----------------------------------------------------
    # 6. Message Flags (Mark as Read / Starred)
    # ----------------------------------------------------
    print("\n▶ 6. Message Flags (Read/Unread, Starred)")
    try:
        mail.select("Drafts")
        res, data = mail.search(None, "ALL")
        all_ids = data[0].split()
        if all_ids:
            mid = all_ids[-1]
            # Flag as \Seen
            t0 = time.time()
            res, _ = mail.store(mid, "+FLAGS", "(\\Seen)")
            dur = round((time.time() - t0) * 1000, 1)
            record("Mark as Read (\\Seen)", res == "OK", dur)

            # Flag as \Flagged (starred)
            t0 = time.time()
            res, _ = mail.store(mid, "+FLAGS", "(\\Flagged)")
            dur = round((time.time() - t0) * 1000, 1)
            record("Star / Flag (\\Flagged)", res == "OK", dur)

            # Unflag
            t0 = time.time()
            res, _ = mail.store(mid, "-FLAGS", "(\\Flagged)")
            dur = round((time.time() - t0) * 1000, 1)
            record("Unstar (-\\Flagged)", res == "OK", dur)
        else:
            record("Flags Test", True, 0, "No messages to flag (skipped)")
    except Exception as e:
        record("Flags Test", False, 0, str(e))

    # ----------------------------------------------------
    # 7. Move to Trash / Bin
    # ----------------------------------------------------
    print("\n▶ 7. Message Deletion / Move to Trash")
    try:
        mail.select("Drafts")
        res, data = mail.search(None, f'SUBJECT "Hydroxide CLI Test Message {ts}"')
        msg_ids = data[0].split()
        if msg_ids:
            mid = msg_ids[-1]
            t0 = time.time()
            res, _ = mail.copy(mid, "Trash")
            dur = round((time.time() - t0) * 1000, 1)
            if res == "OK":
                mail.store(mid, "+FLAGS", "(\\Deleted)")
                mail.expunge()
                record("Move to Trash / Deletion", True, dur, "Successfully moved to Trash without [2011] error")
            else:
                record("Move to Trash / Deletion", False, dur, str(res))
        else:
            record("Move to Trash / Deletion", True, 0, "No test message to delete")
    except Exception as e:
        record("Move to Trash / Deletion", False, 0, str(e))

    # ----------------------------------------------------
    # 8. SMTP Send with Attachment
    # ----------------------------------------------------
    print("\n▶ 8. Outbound SMTP Send")
    recipient = dest_email if dest_email else f"{USERNAME}@protonmail.com"
    try:
        t0 = time.time()
        smtp = smtplib.SMTP(SMTP_HOST, SMTP_PORT)
        res_code, _ = smtp.login(USERNAME, password)
        dur = round((time.time() - t0) * 1000, 1)
        if res_code in (235, 250):
            record("SMTP Authentication", True, dur, f"Connected to {SMTP_HOST}:{SMTP_PORT}")

            # Send outbound email
            out_msg = MIMEMultipart()
            out_msg["From"] = f"{USERNAME}@protonmail.com"
            out_msg["To"] = recipient
            out_msg["Subject"] = f"Hydroxide CLI SMTP Outbound Test - {ts}"
            out_msg.attach(MIMEText("This message was sent via Hydroxide SMTP with an attachment.", "plain"))
            
            smtp_part = MIMEApplication(b"HELLO-WORLD-SMTP-ATTACHMENT-CONTENT\n", Name="hello.txt")
            smtp_part["Content-Disposition"] = 'attachment; filename="hello.txt"'
            out_msg.attach(smtp_part)

            t0 = time.time()
            smtp.send_message(out_msg)
            dur = round((time.time() - t0) * 1000, 1)
            record("SMTP Send with Attachment", True, dur, f"Dispatched to {recipient}")
        else:
            record("SMTP Authentication", False, dur, f"Code: {res_code}")
        smtp.quit()
    except Exception as e:
        record("SMTP Send with Attachment", False, 0, str(e))

    mail.logout()

    # ----------------------------------------------------
    # 9. Final Test Report Matrix
    # ----------------------------------------------------
    log_header("📊 FINAL TEST RESULTS SUMMARY")
    passed_count = sum(1 for r in results if r["passed"])
    total_count = len(results)

    print(f"{'Test Description':<42} | {'Status':<10} | {'Latency':<9} | Details")
    print("-" * 80)
    for r in results:
        stat = "\033[92mPASS\033[0m" if r["passed"] else "\033[91mFAIL\033[0m"
        lat = f"{r['latency_ms']}ms" if r["latency_ms"] > 0 else "-"
        print(f"{r['name']:<42} | {stat:<19} | {lat:<9} | {r['details']}")
    print("-" * 80)
    
    score_color = "\033[92m" if passed_count == total_count else "\033[93m"
    print(f"\nTotal Tests: {total_count}  |  Passed: {score_color}{passed_count}\033[0m  |  Failed: {total_count - passed_count}")
    if passed_count == total_count:
        print("\033[92m🎉 ALL HYDROXIDE FEATURES WORKING FLAWLESSLY!\033[0m\n")
    else:
        print("\033[93m⚠ Some tests need attention. See logs above.\033[0m\n")

if __name__ == "__main__":
    if len(sys.argv) < 2:
        print("Usage: python3 test_mail.py <BRIDGE_PASSWORD> [RECIPIENT_EMAIL]")
        sys.exit(1)
    
    pwd = sys.argv[1]
    recip = sys.argv[2] if len(sys.argv) > 2 else None
    run_comprehensive_suite(pwd, recip)
