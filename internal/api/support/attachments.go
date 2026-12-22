package support

import (
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/storage"
	"cwcloud-api/internal/support"
	"cwcloud-api/internal/web"
)

// the prefix of the storage keys in the database: the objects are stored without it
const storagePrefix = "uploaded_files/"

// attachmentTicket is the ticket of the path, any one for an administrator.
func attachmentTicket(c *web.Ctx) (*models.SupportTicket, *web.Response) {
	id, ok := numericID(c.Str("ticket_id"))
	if !ok {
		return nil, py.Ptr(c.KO(http.StatusBadRequest, "Invalid ticket id", "invalid_ticket_id"))
	}
	find := userTicket
	if py.Val(c.User.IsAdmin) {
		find = anyTicket
	}
	t, err := find(c, id)
	if err != nil {
		return nil, py.Ptr(web.Fail(err))
	}
	if t == nil {
		return nil, py.Ptr(c.KO(http.StatusNotFound, "ticket not found", ""))
	}
	return t, nil
}

// attachment is the one of the parameters.
func attachment(c *web.Ctx) (*models.SupportTicketAttachment, *web.Response) {
	ticket, ok := numericID(c.Str("ticket_id"))
	if !ok {
		return nil, py.Ptr(c.KO(http.StatusBadRequest, "Invalid ticket id", "invalid_ticket_id"))
	}
	id, _ := numericID(c.Str("attachment_id"))
	a, err := db.First[models.SupportTicketAttachment](c.Context(), "WHERE support_ticket_id = $1 AND id = $2", ticket, id)
	if err != nil {
		return nil, py.Ptr(web.Fail(err))
	}
	if a == nil {
		return nil, py.Ptr(c.KO(http.StatusNotFound, "Attachment not found", "attachment_not_found"))
	}
	return a, nil
}

func attachFileToTicket(c *web.Ctx) web.Response {
	ctx := c.Context()
	t, refused := attachmentTicket(c)
	if refused != nil {
		return *refused
	}
	files, err := c.Files("files")
	if err != nil {
		return web.Fail(err)
	}
	if len(files) == 0 {
		return c.KO(http.StatusBadRequest, "No files attached", "no_files_attached")
	}
	for _, f := range files {
		if f.ContentType == "" {
			f.ContentType = "application/octet-stream"
		}
		key := uuid.NewString()
		status, err := upload(key, f.Content, func(local string) py.Dict { return storage.UploadAttachment(ctx, local, key) })
		if err != nil {
			return web.Fail(err)
		}
		if py.IsFalse(status["status"]) {
			return storageFailure(c, status)
		}
		err = db.Insert(ctx, &models.SupportTicketAttachment{
			MimeType: f.ContentType, StorageKey: storagePrefix + key, Name: f.Filename, SupportTicketID: t.ID, UserID: &c.User.ID, CreatedAt: py.Ptr(py.NowISO()),
		})
		if err != nil {
			return web.Fail(err)
		}
		logger.Infof(ctx, "[Support] :paperclip: %s attached the file %s to the support ticket #%d: %s", py.Str(c.User.Email), support.Title(f.Filename), t.ID, support.Title(t.Subject))
	}
	return web.OK(py.Dict{"status": "ok", "message": "file successfully attached", "i18n_code": "file_attached_successfully"})
}

func downloadFilesFromTicket(c *web.Ctx) web.Response {
	if _, refused := attachmentTicket(c); refused != nil {
		return *refused
	}
	a, refused := attachment(c)
	if refused != nil {
		return *refused
	}
	// the name was chosen by the user: it's never a path on the disk
	content, status, err := fetch(c.Context(), a.StorageKey, a.Name, storage.DownloadAttachment)
	if err != nil {
		return web.Fail(err)
	}
	if py.IsFalse(status["status"]) {
		return storageFailure(c, status)
	}
	return web.Bytes(http.StatusOK, contentType(a.Name), content).With("Content-Disposition", disposition(a.Name))
}

func deleteAttachment(c *web.Ctx, ownerOnly bool) web.Response {
	ctx := c.Context()
	a, refused := attachment(c)
	if refused != nil {
		return *refused
	}
	if ownerOnly && !py.Val(c.User.IsAdmin) && (a.UserID == nil || *a.UserID != c.User.ID) {
		return c.KO(http.StatusForbidden, "You are not allowed to delete this attachment", "no_privilege")
	}
	if _, err := db.Delete[models.SupportTicketAttachment](ctx, "WHERE id = $1", a.ID); err != nil {
		return web.Fail(err)
	}
	if status := storage.DeleteAttachment(ctx, path.Base(a.StorageKey)); py.IsFalse(status["status"]) {
		return storageFailure(c, status)
	}
	return web.OK(py.Dict{"status": "ok", "message": "file successfully deleted", "i18n_code": "file_deleted_successfully"})
}

// disposition is the header of a file to download: the name is encoded unless it only
// has safe characters.
func disposition(name string) string {
	quoted := strings.NewReplacer("+", "%20", "%2F", "/").Replace(url.QueryEscape(name))
	if quoted == name {
		return `attachment; filename="` + name + `"`
	}
	return "attachment; filename*=utf-8''" + quoted
}

// contentTypes doesn't depend on the files of the system.
var contentTypes = map[string]string{
	".bmp": "image/bmp", ".css": "text/css", ".csv": "text/csv", ".doc": "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document", ".gif": "image/gif", ".gz": "application/gzip",
	".htm": "text/html", ".html": "text/html", ".ico": "image/vnd.microsoft.icon", ".jpeg": "image/jpeg", ".jpg": "image/jpeg",
	".js": "text/javascript", ".json": "application/json", ".md": "text/markdown", ".mov": "video/quicktime", ".mp3": "audio/mpeg",
	".mp4": "video/mp4", ".pdf": "application/pdf", ".png": "image/png", ".ppt": "application/vnd.ms-powerpoint",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation", ".py": "text/x-python", ".rtf": "text/rtf",
	".sh": "application/x-sh", ".svg": "image/svg+xml", ".tar": "application/x-tar", ".tif": "image/tiff", ".tiff": "image/tiff",
	".txt": "text/plain", ".wav": "audio/x-wav", ".webm": "video/webm", ".webp": "image/webp", ".xls": "application/vnd.ms-excel",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", ".xml": "text/xml", ".zip": "application/zip",
}

func deleteFilesFromTicket(c *web.Ctx) web.Response  { return deleteAttachment(c, true) }
func unattachFileFromTicket(c *web.Ctx) web.Response { return deleteAttachment(c, false) }

func contentType(name string) string {
	t := contentTypes[strings.ToLower(filepath.Ext(name))]
	if t == "" {
		t = "text/plain"
	}
	if strings.HasPrefix(t, "text/") {
		t += "; charset=utf-8"
	}
	return t
}
