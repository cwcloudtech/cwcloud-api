package mail

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"cwcloud-api/internal/adapters/emails"
	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/db"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/py"
)

// The emails sent by the users are counted per user and per month (UTC): +1 per address
// in "to", "cc" or "bcc".

// The sources of a counted email.
const (
	SourceEmailAPI      = "email_api"
	SourceAdminEmailAPI = "admin_email_api"
	SourceContactForm   = "contact_form"
)

var (
	emailsSent    = obs.NewCounter("emails_sent", "Emails sent by the users (one per to, cc or bcc address)", "source", "user_email")
	emailsFailed  = obs.NewCounter("emails_failed", "Emails of the users that could not be sent (one per to, cc or bcc address)", "source", "user_email")
	monthlyEmails = obs.NewGauge("user_monthly_emails", "Emails sent by a user during the month", "user_email", "month")
)

// atomic: the concurrent sendings of an user can't lose a count
const addUsage = `
	INSERT INTO email_usage (user_id, month, count, data) VALUES ($1, $2, $3::int, jsonb_build_object($4::text, $3::int))
	ON CONFLICT (user_id, month) DO UPDATE SET
		count = email_usage.count + EXCLUDED.count,
		data = email_usage.data || jsonb_build_object($4::text, COALESCE((email_usage.data->>$4::text)::int, 0) + EXCLUDED.count),
		updated_at = NOW()
	RETURNING count`

const removeUsage = `
	UPDATE email_usage SET
		count = GREATEST(count - $3::int, 0),
		data = data || jsonb_build_object($4::text, GREATEST(COALESCE((data->>$4::text)::int, 0) - $3::int, 0)),
		updated_at = NOW()
	WHERE user_id = $1 AND month = $2
	RETURNING count`

// CurrentMonth is the month being counted, YYYY-MM.
func CurrentMonth() string { return time.Now().UTC().Format("2006-01") }

// SetMonthlyEmails is the gauge of the emails sent by an user.
func SetMonthlyEmails(ctx context.Context, email, month string, count int) {
	monthlyEmails.Set(ctx, count, obs.Labels{"user_email": email, "month": month})
}

// countRecipients is one per address really mailed: the adapters drop the duplicates,
// and mail the default expeditor when there's no "to".
func countRecipients(email py.Dict) int {
	n := func(field string) int { l, _ := email[field].([]string); return len(l) }
	email = emails.DedupeRecipients(email)
	return max(n("to"), 1) + n("cc") + n("bcc")
}

// IsSent tells whether the answer of an adapter is a success.
func IsSent(result py.Dict) bool { return py.IsTrue(result["status"]) && result["disabled"] != true }

// SendAndCount sends an email of the user. Its recipients are counted before the sending
// and given back when it fails. A counting issue never prevents an email from being sent.
func SendAndCount(ctx context.Context, u *models.User, email py.Dict, source string, send func(context.Context, py.Dict) py.Dict) (result py.Dict) {
	nb, month, address := countRecipients(email), CurrentMonth(), py.Val(u.Email)
	labels := obs.Labels{"source": source, "user_email": address}

	// the count of the month, nil when it can't be saved
	var count *int
	save := func(query string) {
		var n int
		// the count goes on even if the caller has left
		err := db.Q(ctx).QueryRow(cid.Detach(ctx), query, u.ID, month, nb, source).Scan(&n)
		count = &n
		if err != nil {
			count = nil
			if !errors.Is(err, pgx.ErrNoRows) {
				logger.Errorf(ctx, "[email_usage] could not update the count of the user #%d: e.type = %T, e.msg = %v", u.ID, err, err)
			}
		}
	}
	save(addUsage)

	// deferred, so that a panic of the sending gives the count back too
	defer func() {
		if IsSent(result) {
			emailsSent.Add(ctx, int64(nb), labels)
		} else {
			if count != nil {
				save(removeUsage)
			}
			if result["disabled"] != true {
				emailsFailed.Add(ctx, int64(nb), labels)
			}
		}
		if count != nil {
			SetMonthlyEmails(ctx, address, month, *count)
		}
	}()
	return send(ctx, email)
}
