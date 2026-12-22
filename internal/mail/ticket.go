package mail

import (
	"context"

	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

// OpenContactFormTicket opens the support ticket of a request sent through a contact
// form which has support_ticket, once its email is really sent. It returns the id of
// the ticket, nil when it could not be opened (which is logged, and never an error for
// the sender). The body is the one given to ContactForm.
//
// It's set at the start by the application (support.OpenContactFormTicket): this package
// is used by the one which handles the tickets.
var OpenContactFormTicket func(ctx context.Context, form *models.ContactForm, sender string, subject any, body py.Dict) *int64
