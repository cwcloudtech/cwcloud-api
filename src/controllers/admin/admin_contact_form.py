from fastapi.responses import JSONResponse
from fastapi import HTTPException

from datetime import datetime
from entities.ContactForm import ContactForm
from entities.User import User
from utils.common import is_empty, is_not_empty
from utils.observability.cid import get_current_cid
from utils.dynamic_name import generate_hashed_name

def get_all_forms(db):
    return ContactForm.getAllContactForms(db)

def get_form_by_id(form_id, db):
    return ContactForm.findContactFormById(form_id, db)

def _user_not_found():
    return JSONResponse(content = {
        'status': 'ko',
        'error': 'user not found',
        'i18n_code': 'user_not_found',
        'cid': get_current_cid()
    }, status_code = 404)

def add_form(payload, db):
    if is_empty(User.getUserById(payload.user_id, db)):
        return _user_not_found()
    try:    
        new_form = ContactForm(**payload.dict())
        new_form.support_ticket = payload.support_ticket is True
        hash, hashed_form_name = generate_hashed_name(new_form.name)
        new_form.name = hashed_form_name
        new_form.hash = hash
        current_date = datetime.now().date().strftime('%Y-%m-%d')
        new_form.created_at = current_date
        new_form.updated_at = current_date
        new_form.save(db)

        return JSONResponse(content = {
            'status': 'ok',
            'message': 'Contact form successfully created',
            'id': str(new_form.id),
            'i18n_code': 'contact_form_created'
        }, status_code = 201)

    except HTTPException as e:
        return JSONResponse(content = {
            'status': 'ko',
            'message': e.detail,
            'cid': get_current_cid()
        }, status_code = e.status_code)
        
def update_form(form_id, payload, db):
    form = ContactForm.findContactFormById(form_id, db)
    if not form:
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'Contact form not found',
            'i18n_code': 'contact_form_not_found',
            'cid': get_current_cid()
        }, status_code = 404)

    if is_not_empty(payload.user_id) and payload.user_id != form.user_id:
        if is_empty(User.getUserById(payload.user_id, db)):
            return _user_not_found()
        ContactForm.updateOwner(form_id, payload.user_id, db)

    payload.name = "{}-{}".format(payload.name, form.hash)
    ContactForm.updateInfo(form_id, payload.name, payload.mail_from, payload.mail_to, payload.copyright_name, payload.logo_url, payload.trusted_ips, db)
    if payload.support_ticket is not None:
        ContactForm.updateSupportTicket(form_id, payload.support_ticket, db)

    return JSONResponse(content = {
        'status': 'ok',
        'message': 'Contact form successfully updated',
        'id': form_id,
        'i18n_code': 'contact_form_updated'
    })
    
def remove_form(form_id, db):
    form = ContactForm.findContactFormById(form_id, db)
    if not form:
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'Contact form not found',
            'i18n_code': 'contact_form_not_found',
            'cid': get_current_cid()
        }, status_code = 404)
    
    ContactForm.deleteContactForm(form_id, db)

    return JSONResponse(content = {
        'status': 'ok',
        'message': 'Contact form successfully deleted',
        'id': form_id,
        'i18n_code': 'contact_form_deleted'
    })
