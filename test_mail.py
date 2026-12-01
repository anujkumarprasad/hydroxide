#!/usr/bin/env python3
import argparse
import getpass
import time
import hashlib
import imaplib
import smtplib
from email.mime.text import MIMEText
from email.mime.multipart import MIMEMultipart
from email.mime.application import MIMEApplication
import email
import uuid

IMAP_HOST = "127.0.0.1"
IMAP_PORT = 1143
SMTP_HOST = "127.0.0.1"
SMTP_PORT = 1025
TIMEOUT = 45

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

def run_comprehensive_suite(username, password, from_email, dest_email):
    results.clear()
    log_header("🚀 HYDROXIDE COMPREHENSIVE CLI TEST SUITE")

    # ----------------------------------------------------
    # 1. IMAP Connect & Login
    # ----------------------------------------------------
    print("▶ 1. IMAP Connection & Authentication")
    mail = None
    try:
        t0 = time.time()
        mail = imaplib.IMAP4(IMAP_HOST, IMAP_PORT, timeout=TIMEOUT)
        res, data = mail.login(username, password)
        dur = round((time.time() - t0) * 1000, 1)
        if res == "OK":
            record("IMAP Authentication", True, dur, "Logged in as " + username)
        else:
            record("IMAP Authentication", False, dur, str(data))
            return 1
    except Exception as e:
        record("IMAP Authentication", False, 0, str(e))
        return 1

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
    ts = uuid.uuid4().hex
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
    msg["From"] = from_email
    msg["To"] = from_email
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
    target_uid = None
    if appended:
        try:
            selected, _ = mail.select("Drafts")
            if selected != "OK":
                raise RuntimeError("Could not select Drafts")
            res, data = mail.uid("SEARCH", None, f'SUBJECT "Hydroxide CLI Test Message {ts}"')
            msg_ids = data[0].split() if res == "OK" and data and data[0] else []
            if len(msg_ids) == 1 and msg_ids[0].isdigit():
                target_uid = msg_ids[0]
                t0 = time.time()
                res, fetch_data = mail.uid("FETCH", target_uid, "(BODY.PEEK[])")
                dur = round((time.time() - t0) * 1000, 1)
                
                downloaded_attachment = None
                literal = next((part[1] for part in (fetch_data or []) if isinstance(part, tuple)), None)
                if res == "OK" and literal is not None:
                    parsed = email.message_from_bytes(literal)
                    if parsed["Subject"] != msg["Subject"]:
                        target_uid = None
                        raise RuntimeError("Fetched draft does not match this test run")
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
                    target_uid = None
                    record("Download Attachment & Verify Integrity", False, dur, "Could not confirm the test draft")
            else:
                record("Download Attachment & Verify Integrity", False, 0, "Could not uniquely identify the appended draft")
        except Exception as e:
            target_uid = None
            record("Download Attachment & Verify Integrity", False, 0, str(e))
    else:
        record("Download Attachment & Verify Integrity", False, 0, "Not run: append failed")

    # ----------------------------------------------------
    # 6. Message Flags (Mark as Read / Starred)
    # ----------------------------------------------------
    print("\n▶ 6. Message Flags (Read/Unread, Starred)")
    try:
        if target_uid:
            # Flag as \Seen
            t0 = time.time()
            res, _ = mail.uid("STORE", target_uid, "+FLAGS", "(\\Seen)")
            dur = round((time.time() - t0) * 1000, 1)
            record("Mark as Read (\\Seen)", res == "OK", dur)

            # Flag as \Flagged (starred)
            t0 = time.time()
            res, _ = mail.uid("STORE", target_uid, "+FLAGS", "(\\Flagged)")
            dur = round((time.time() - t0) * 1000, 1)
            record("Star / Flag (\\Flagged)", res == "OK", dur)

            # Unflag
            t0 = time.time()
            res, _ = mail.uid("STORE", target_uid, "-FLAGS", "(\\Flagged)")
            dur = round((time.time() - t0) * 1000, 1)
            record("Unstar (-\\Flagged)", res == "OK", dur)
        else:
            record("Flags Test", False, 0, "Not run: no verified test draft")
    except Exception as e:
        record("Flags Test", False, 0, str(e))

    # ----------------------------------------------------
    # 7. Move to Trash / Bin
    # ----------------------------------------------------
    print("\n▶ 7. Message Deletion / Move to Trash")
    try:
        if target_uid:
            t0 = time.time()
            # A single UID MOVE avoids expunging other messages marked Deleted.
            res, _ = mail.uid("MOVE", target_uid, "Trash")
            dur = round((time.time() - t0) * 1000, 1)
            if res == "OK":
                record("Move to Trash / Deletion", True, dur, "Test draft moved to Trash")
            else:
                record("Move to Trash / Deletion", False, dur, str(res))
        else:
            record("Move to Trash / Deletion", False, 0, "Not run: no verified test draft")
    except Exception as e:
        record("Move to Trash / Deletion", False, 0, str(e))

    # ----------------------------------------------------
    # 8. SMTP Send with Attachment
    # ----------------------------------------------------
    if dest_email is not None:
        run_smtp_test(username, password, from_email, dest_email, ts)

    try:
        mail.logout()
    except (imaplib.IMAP4.error, OSError):
        pass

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
        print("\033[92mAll checks in this run passed.\033[0m\n")
        if dest_email is not None:
            print("Confirm SMTP delivery in the recipient's inbox.")
    else:
        print("\033[93m⚠ Some tests need attention. See logs above.\033[0m\n")
    return 0 if passed_count == total_count else 1

def run_smtp_test(username, password, from_email, recipient, run_id):
    print("\n▶ 8. Outbound SMTP Send")
    smtp = None
    try:
        t0 = time.time()
        smtp = smtplib.SMTP(SMTP_HOST, SMTP_PORT, timeout=TIMEOUT)
        res_code, _ = smtp.login(username, password)
        dur = round((time.time() - t0) * 1000, 1)
        if res_code not in (235, 250):
            record("SMTP Authentication", False, dur, f"Code: {res_code}")
            return
        record("SMTP Authentication", True, dur, f"Connected to {SMTP_HOST}:{SMTP_PORT}")

        out_msg = MIMEMultipart()
        out_msg["From"] = from_email
        out_msg["To"] = recipient
        out_msg["Subject"] = f"Hydroxide CLI SMTP Outbound Test - {run_id}"
        out_msg.attach(MIMEText("This message was sent via Hydroxide SMTP with an attachment.", "plain"))

        smtp_part = MIMEApplication(b"HELLO-WORLD-SMTP-ATTACHMENT-CONTENT\n", Name="hello.txt")
        smtp_part["Content-Disposition"] = 'attachment; filename="hello.txt"'
        out_msg.attach(smtp_part)

        t0 = time.time()
        smtp.send_message(out_msg)
        dur = round((time.time() - t0) * 1000, 1)
        record("SMTP Send with Attachment", True, dur, f"SMTP accepted '{out_msg['Subject']}' for {recipient}")
    except Exception as e:
        record("SMTP Send with Attachment", False, 0, str(e))
    finally:
        if smtp is not None:
            smtp.close()

if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="Run live IMAP checks and send one real SMTP test message.")
    parser.add_argument("--username", required=True, help="Exact Hydroxide account username")
    parser.add_argument("--from-email", required=True, help="Full Proton email address for this account")
    delivery = parser.add_mutually_exclusive_group()
    delivery.add_argument("--to", help="Recipient address; defaults to --from-email (send to yourself)")
    delivery.add_argument("--imap-only", action="store_true", help="Run IMAP checks without sending email")
    args = parser.parse_args()
    password = getpass.getpass("Bridge password: ")
    recipient = None if args.imap_only else args.to or args.from_email
    raise SystemExit(run_comprehensive_suite(args.username, password, args.from_email, recipient))
