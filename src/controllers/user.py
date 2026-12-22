import hashlib
import json

from datetime import datetime, timedelta
from urllib.error import HTTPError
from jose.exceptions import ExpiredSignatureError, JOSEError, JWTError

from entities.iot.Device import Device
from fastapi import HTTPException
from fastapi.responses import JSONResponse

from entities.User import User

from utils.common import generate_hash_password, is_boolean, is_empty, is_false, is_not_empty, is_true, verify_password, get_env_int
from utils.encoder import AlchemyEncoder
from utils.env_vars import DOMAIN
from utils.jwt import jwt_decode, jwt_encode
from utils.logger import log_msg
from utils.mail import send_confirmation_email, send_forget_password_email
from utils.gitlab import create_gitlab_user
from utils.security import check_password, is_not_email_valid
from utils.observability.cid import get_current_cid

#? the confirmation link mailed at signup stays valid this long (a new one can be asked from /confirm)
CONFIRMATION_TOKEN_TTL_HOURS = get_env_int('CONFIRMATION_TOKEN_TTL_HOURS', 48)
CONFIRMATION_PURPOSE = 'account_confirmation'
PASSWORD_RESET_TOKEN_TTL_MINUTES = get_env_int('PASSWORD_RESET_TOKEN_TTL_MINUTES', 15)
PASSWORD_RESET_PURPOSE = 'password_reset'  # nosec B105

def confirmation_link(user):
    token = jwt_encode({
        "exp": (datetime.now() + timedelta(hours = CONFIRMATION_TOKEN_TTL_HOURS)).timestamp(),
        "id": user.id,
        "email": user.email,
        "purpose": CONFIRMATION_PURPOSE,
        "time": datetime.now().strftime("%m/%d/%Y, %H:%M:%S")
    })
    return "{}/confirmation/{}".format(DOMAIN, token)

def send_account_confirmation(user):
    """Mail the link that confirms (activates) the account."""
    return send_confirmation_email(user.email, confirmation_link(user), "Confirm your account")

def get_current_user_data(current_user, db):
    user = User.getUserById(current_user.id, db)
    if is_empty(user):
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'user not found', 
            'i18n_code': 'user_not_found',
            'cid': get_current_cid()
        }, status_code = 404)
    return user

def update_user_informations(current_user, payload, db):
    if is_not_email_valid(payload.email):
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'email is not valid', 
            'i18n_code': 'not_valid_email',
            'cid': get_current_cid()
        }, status_code = 400)

    user = User.getUserById(current_user.id, db)
    if user and int(user.id) != int(current_user.id) :
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'email already exists', 
            'i18n_code': 'email_exist',
            'cid': get_current_cid()            
        },status_code = 409)

    User.updateUser(current_user.id, payload, db)
    return JSONResponse(content = {
            'status': 'ok',
            'message': 'user successfully updated', 
            'i18n_code': 'user_updated'
        }, status_code = 200)

def create_user_account(payload, db):
    try:
        email = payload.email
        password = payload.password

        if is_not_email_valid(email):
            return JSONResponse(content = {
                'status': 'ko',
                'error': 'email is not valid', 
                'i18n_code': 'not_valid_email',
                'cid': get_current_cid()
            }, status_code = 400)

        check = check_password(password)
        if is_false(check['status']):
            return JSONResponse(content ={
                'status': 'ko',
                'error': 'the password is invalid', 
                'i18n_code': check['i18n_code'],
                'cid': get_current_cid()
            }, status_code = 400)

        exist_user = User.getUserByEmail(email, db)
        if exist_user:
            return JSONResponse(content = {
                'status': 'ko',
                'error': 'email already exists', 
                'i18n_code': 'email_exist',
                'cid': get_current_cid()
            }, status_code = 409)

        payload.password = generate_hash_password(password)

        new_user = User(**payload.dict())
        new_user.save(db)

        create_gitlab_user(email)

        log_msg("INFO", f"[api_user_signup] User {email} has joined comwork cloud")
        log_msg("INFO", f"[api_user_signup] Sending confirmation email to {email}")
        send_account_confirmation(new_user)

        return JSONResponse(content = {
            'status': 'ok',
            'message': 'user successfully created',
            'i18n_code': 'user_created',
            'id': new_user.id
        }, status_code = 201)

    except HTTPException as e:
        return JSONResponse(content = {
            'status': 'ko',
            'error': e.msg, 
            'i18n_code': e.headers['i18n_code'],
            'cid': get_current_cid()
        }, status_code = e.code)

def get_user_cloud_statistics(current_user, db):
    from entities.Instance import Instance
    from entities.Project import Project
    from entities.Bucket import Bucket
    from entities.Registry import Registry
    instances = len(Instance.getActiveUserInstances(current_user.id, db))
    projects = len(Project.getUserProjects(current_user.id, db))
    buckets = len(Bucket.getAllUserBuckets(current_user.id, db))
    registries = len(Registry.getAllUserRegistries(current_user.id, db))

    return JSONResponse(content = {"projects": projects, "instances": instances, "buckets": buckets, "registries": registries}, status_code = 200)

def get_user_cloud_resources(current_user, db):
    from entities.Instance import Instance
    instances = Instance.getActiveUserInstances(current_user.id, db)
    instancesJson = json.loads(json.dumps(instances, cls = AlchemyEncoder))

    from entities.Project import Project
    projects = Project.getUserProjects(current_user.id, db)
    projectsJson = json.loads(json.dumps(projects, cls = AlchemyEncoder))

    from entities.Bucket import Bucket
    buckets = Bucket.getAllUserBuckets(current_user.id, db)
    bucketsJson = json.loads(json.dumps(buckets, cls = AlchemyEncoder))

    from entities.Registry import Registry
    registries = Registry.getAllUserRegistries(current_user.id, db)
    registriesJson = json.loads(json.dumps(registries, cls = AlchemyEncoder))

    return JSONResponse(content = {"projects": projectsJson, "instances": instancesJson, "buckets": bucketsJson, "registries": registriesJson}, status_code = 200)

def update_user_password(current_user, payload, db):
    new_password = payload.new_password
    check = check_password(new_password)
    if is_false(check["status"]):
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'the password is invalid', 
            'i18n_code': check['i18n_code'],
            'cid': get_current_cid()
        }, status_code = 400)

    user = User.getUserById(current_user.id, db)
    if not user:
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'user not found', 
            'i18n_code': 'user_not_found',
            'cid': get_current_cid()
        }, status_code = 409)

    if not verify_password(payload.old_password, user.password):
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'wrong password', 
            'i18n_code': 'wrong_password',
            'cid': get_current_cid()
        }, status_code = 409)

    User.updateUserPassword(user.id, new_password, db)
    return JSONResponse(content = {
        'status': 'ok',
        'message': 'user successfully updated', 
        'i18n_code': 'user_updated'
        }, status_code = 200)

def _password_version(user):
    """Changes with the password, so that a reset link only works once."""
    return hashlib.sha256("{}".format(user.password).encode()).hexdigest()[:16]

def password_reset_token(user):
    return jwt_encode({
        "exp": (datetime.now() + timedelta(minutes = PASSWORD_RESET_TOKEN_TTL_MINUTES)).timestamp(),
        "id": user.id,
        "email": user.email,
        "purpose": PASSWORD_RESET_PURPOSE,
        "version": _password_version(user),
        "time": datetime.now().strftime("%m/%d/%Y, %H:%M:%S")
    })

def is_password_reset_token(token, user):
    """Only the token of the link mailed to this user: never a session, a confirmation
    or a device one, which are signed with the same key."""
    if is_empty(token) or user is None:
        return False
    try:
        data = jwt_decode(token)
    except JOSEError:
        return False
    return data.get('purpose') == PASSWORD_RESET_PURPOSE and data.get('id') == user.id \
        and data.get('email') == user.email and data.get('version') == _password_version(user)

def forget_password_email(payload, db):
    try:
        email = payload.email
        if is_not_email_valid(email):
            return JSONResponse(content = {
                'status': 'ko',
                'error': 'invalid email', 
                'i18n_code': 'not_valid_email',
                'cid': get_current_cid()
            }, status_code = 400)

        user = User.getUserByEmail(email, db)
        if not user:
            return JSONResponse(content = {
                'status': 'ko',
                'error': 'user not found', 
                'i18n_code': 'user_not_found'
            }, status_code = 409)

        subject = "Forgotten password"
        activation_link = "{}/reset-password/{}".format(DOMAIN, password_reset_token(user))
        send_forget_password_email(user.email, activation_link, subject)
        log_msg("INFO", f"[api_reset_password] User {user.email} requested a reset password email")

        return JSONResponse(content = {
            'status': 'ok',
            "message": "successfully sent reset password email",
            "i18n_code": "reset_password_success"
        }, status_code = 200)

    except HTTPException as e:
        return JSONResponse(content = {
            'status': 'ko',
            'error': e.msg, 
            'i18n_code': e.headers['i18n_code'],
            'cid': get_current_cid()
        }, status_code = e.code)

def user_reset_password(payload, db):
    try:
        email = payload.email
        password = payload.password
        if is_not_email_valid(email):
            return JSONResponse(content = {
                'status': 'ko',
                'error': 'invalid email', 
                'i18n_code': 'not_valid_email',
                'cid': get_current_cid()
            }, status_code = 400)

        check = check_password(password)
        if is_false(check["status"]):
            return JSONResponse(content = {
                'status': 'ko',
                'error': 'the password is invalid', 
                'i18n_code': check['i18n_code'],
                'cid': get_current_cid()
            }, status_code = 400)

        user = User.getUserByEmail(email, db)
        #? the same answer for an unknown user: it doesn't tell which emails have an account
        if not is_password_reset_token(payload.token, user):
            return JSONResponse(content = {
                'status': 'ko',
                'error': 'the reset link is invalid or has expired',
                'i18n_code': 'reset_link_invalid',
                'cid': get_current_cid()
            }, status_code = 400)

        User.updateUserPasswordAndConfirm(user.id, password, db)
        return JSONResponse(content = {
            'status': 'ok',
            'message': 'user successfully updated',
            'i18n_code': 'user_updated'
        }, status_code = 200)

    except HTTPException as e:
        return JSONResponse(content = {
            'status': 'ko',
            'error': e.msg, 
            'i18n_code': e.headers['i18n_code'],
            'cid': get_current_cid()
        }, status_code = e.code)

def verify_user_token(token, db):
    if is_empty(token):
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'a confirmation token is mandatory', 
            'i18n_code': 'confirm_token_mandatory',
            'cid': get_current_cid()
        }, status_code = 400)

    try:
        data = jwt_decode(token)
        user = User.getUserByEmail(data["email"], db)
        if not user:
            return JSONResponse(content = {
                'status': 'ko',
                'error': 'user not found', 
                'i18n_code': 'user_not_found',
                'cid': get_current_cid()
            }, status_code = 404)

        return JSONResponse(content = {
            'status': 'ok',
            'email': user.email, 
            'message': 'user verified', 
            'i18n_code': 'user_verified'
        }, status_code = 200)

    except HTTPException as e:
        return JSONResponse(content = {
            'status': 'ko',
            'error': e.msg, 
            'i18n_code': e.headers['i18n_code'],
            'cid': get_current_cid()
        }, status_code = e.code)

    except ExpiredSignatureError as e:
        log_msg("WARN", "[user][verify_user_token] expired signature: e.type = {}, e.msg = {}".format(type(e), e))
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'user verification failed', 
            'i18n_code': 'user_verification_failed',
            'cid': get_current_cid()
        }, status_code = 400)

    except JOSEError as e:
        log_msg("WARN", "[user][verify_user_token] invalid jwt token: e.type = {}, e.msg = {}".format(type(e), e))
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'invalid jwt token', 
            'i18n_code': 'invalid_jwt_token',
            'cid': get_current_cid()
        }, status_code = 400)

    except Exception as e:
        log_msg("ERROR", "[user][verify_user_token] err :{}".format(e))
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'technical error', 
            'i18n_code': 'technical_error',
            'cid': get_current_cid()
        }, status_code = 500)

def confirm_user_account(token, db):
    if is_empty(token):
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'a confirmation token is mandatory', 
            'i18n_code': 'confirm_token_mandatory',
            'cid': get_current_cid()
        }, status_code = 400)

    try:
        data = jwt_decode(token)
        if data.get('purpose', CONFIRMATION_PURPOSE) != CONFIRMATION_PURPOSE or is_empty(data.get('email')):
            raise JWTError('not a confirmation token')
        user = User.getUserByEmail(data['email'], db)
        if not user:
            return JSONResponse(content = {
                'status': 'ko',
                'error': 'user not found', 
                'i18n_code': 'user_not_found',
                'cid': get_current_cid()
            }, status_code = 404)
        if user.confirmed:
            return JSONResponse(content = {
                'status': 'ko',
                'error': 'user already confirmed', 
                'i18n_code': 'user_already_confirmed',
                'cid': get_current_cid()
            }, status_code = 409)

        User.updateConfirmation(user.id, True, db)

        device = Device.getUserLatestInactiveDevice(user.email, db)
        if is_not_empty(device):
            Device.activateDevice(device.id, db)

        return JSONResponse(content = {
            'status': 'ok',
            'email': user.email, 
            'message': 'user successfully confirmed', 
            'i18n_code': 'user_confirmed'
        }, status_code = 200)

    except HTTPException as e:
        return JSONResponse(content = {
            'status': 'ko',
            'error': e.msg, 
            'i18n_code': e.headers['i18n_code'],
            'cid': get_current_cid()
        }, status_code = e.code)

    except ExpiredSignatureError:
        #? before JWTError (its parent class): an expired link can be sent again from /confirm
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'the confirmation link has expired',
            'i18n_code': 'confirmation_link_expired',
            'cid': get_current_cid()
        }, status_code = 400)

    except JWTError as e:
        log_msg('WARN', '[user][confirm_user_account] invalid jwt token :{}'.format(e))
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'invalid jwt token', 
            'i18n_code': 'invalid_jwt_token',
            'cid': get_current_cid()
        }, status_code = 400)

    except Exception as e:
        log_msg('ERROR', '[user][confirm_user_account] e.type = {}, e.msg = {}'.format(type(e), e))
        return JSONResponse(content = {
            'status': 'ko',
            'error': 'technical error', 
            'i18n_code': 'technical_error',
            'cid': get_current_cid()
        }, status_code = 500)

def confirmation_email(payload, db):
    try:
        email = payload.email
        if is_not_email_valid(email):
            return JSONResponse(content = {
                'status': 'ko',
                'error': 'email is not valid', 
                'i18n_code': 'not_valid_email',
                'cid': get_current_cid()
            }, status_code = 400)

        user = User.getUserByEmail(email, db)
        if not user:
            return JSONResponse(content = {
                'status': 'ko',
                'error': 'user not found', 
                'i18n_code': 'user_not_found',
                'cid': get_current_cid()
            }, status_code = 404)
        if user.confirmed:
            return JSONResponse(content = {
                'status': 'ko',
                'error': 'user already confirmed', 
                'i18n_code': 'user_already_confirmed',
                'cid': get_current_cid()
            }, status_code = 409)

        log_msg("INFO", f"[api_confirm_account] User {user.email} requested a confirm account email")
        send_account_confirmation(user)

        return JSONResponse(content = {
            'status': 'ok',
            "message": "successfully send email confirmation",
            "i18n_code": "success_confirmation_email"
        }, status_code = 200)

    except HTTPError as e:
        return JSONResponse(content = {
            'status': 'ko',
            'error': e.msg, 
            'i18n_code': e.headers['i18n_code'],
            'cid': get_current_cid()
        }, status_code = e.code)
