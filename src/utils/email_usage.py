"""Emails sent by the users (email API, contact forms...), counted per user and
per month (UTC): +1 per address in "to", "cc" or "bcc"."""

from datetime import datetime, timezone

from sqlalchemy import text

from adapters.emails.EmailAdapter import EmailAdapter
from utils.common import is_true
from utils.logger import log_msg
from utils.observability.counter import add_to_counter, create_counter
from utils.observability.gauge import create_gauge, set_gauge

SOURCE_EMAIL_API = 'email_api'
SOURCE_ADMIN_EMAIL_API = 'admin_email_api'
SOURCE_CONTACT_FORM = 'contact_form'

_sent_labels = ['source', 'user_email']
_emails_sent = create_counter("emails_sent", "Emails sent by the users (one per to, cc or bcc address)", _sent_labels)
_emails_failed = create_counter("emails_failed", "Emails of the users that could not be sent (one per to, cc or bcc address)", _sent_labels)
_monthly_emails = create_gauge("user_monthly_emails", "Emails sent by a user during the month", ['user_email', 'month'])

#? atomic: the concurrent sendings of a user can't lose a count
_ADD = text("""
    INSERT INTO email_usage (user_id, month, count, data) VALUES (:user_id, :month, :nb, jsonb_build_object(CAST(:source AS text), CAST(:nb AS int)))
    ON CONFLICT (user_id, month) DO UPDATE SET
        count = email_usage.count + EXCLUDED.count,
        data = email_usage.data || jsonb_build_object(CAST(:source AS text), COALESCE((email_usage.data->>:source)::int, 0) + EXCLUDED.count),
        updated_at = NOW()
    RETURNING count
""")

_REMOVE = text("""
    UPDATE email_usage SET
        count = GREATEST(count - :nb, 0),
        data = data || jsonb_build_object(CAST(:source AS text), GREATEST(COALESCE((data->>:source)::int, 0) - :nb, 0)),
        updated_at = NOW()
    WHERE user_id = :user_id AND month = :month
    RETURNING count
""")

def current_month():
    return datetime.now(timezone.utc).strftime('%Y-%m')

def count_recipients(email):
    """One per address really mailed: the adapters drop the duplicates, and mail
    the default expeditor when there's no "to"."""
    recipients = EmailAdapter.dedupe_recipients(None, email)
    return max(len(recipients['to']), 1) + len(recipients.get('cc', [])) + len(recipients.get('bcc', []))

def _execute(query, params, db):
    """The new count of the month, None if it can't be saved: a counting issue
    never prevents an email from being sent."""
    try:
        row = db.execute(query, params).first()
        db.commit()
        return row[0] if row else None
    except Exception as e:
        db.rollback()
        log_msg("ERROR", "[email_usage] could not update the count of the user #{}: e.type = {}, e.msg = {}".format(params['user_id'], type(e).__name__, e))
        return None

def is_sent(result):
    return isinstance(result, dict) and is_true(result.get('status')) and result.get('disabled') is not True

def send_and_count(user, email, source, db, send):
    """Send an email of a user with `send()` and count its recipients. They're
    counted before the sending and given back if it fails."""
    nb = count_recipients(email)
    user_email = user.email
    params = {'user_id': user.id, 'month': current_month(), 'nb': nb, 'source': source}
    labels = {'source': source, 'user_email': user_email}

    count = _execute(_ADD, params, db)
    result = None
    try:
        result = send()
    finally:
        if is_sent(result):
            add_to_counter(_emails_sent, nb, labels)
        else:
            if count is not None:
                count = _execute(_REMOVE, params, db)
            if not isinstance(result, dict) or result.get('disabled') is not True:
                add_to_counter(_emails_failed, nb, labels)

        if count is not None:
            set_gauge(_monthly_emails, count, {'user_email': user_email, 'month': params['month']})

    return result
