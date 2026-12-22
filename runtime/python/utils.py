"""Helpers which are always available in the python functions: the program which runs a
function starts with "from utils import *", so nothing has to be imported. The names
defined by the function win.

They can be imported explicitly too, from utils or from the module they belong to in the
CWCloud API: "from utils.common import is_empty".

Importing this module is cheap and can't fail: only the standard library, no network
and no required environment variable.
"""

import base64
import json as _json
import math
import os
import re
import secrets
import string
import sys
import time

from datetime import datetime
from types import ModuleType

HTTP_REQUEST_TIMEOUT = 60

_date_hour_format_iso = "%Y-%m-%dT%H:%M:%S"
_date_hour_format_space = "%Y-%m-%d %H:%M:%S"
_date_hour_format_timezone = "%Y-%m-%dT%H:%M:%S.%fZ"
_simple_date_format = "%Y-%m-%d"
_allowed_chars_metric_pattern = re.compile(r'[^a-zA-Z0-9]')
_log_levels = {"debug": 0, "notice": 0, "warning": 2, "warn": 2, "error": 3, "fatal": 3, "crit": 3}

def cwcloud_parse_response(r):
    """The JSON body of a response of requests, with its status and its status_code."""
    payload = {}
    try:
        payload = r.json()
    except Exception:
        payload['raw_body'] = r.content

    if 'status' not in payload:
        payload['status'] = r.status_code >= 200 and r.status_code < 400

    if 'status_code' not in payload:
        payload['status_code'] = r.status_code

    return payload

def log_msg(log_level, message, is_public = False):
    """Writes a log, which is thus a part of the output of the function: the level is
    the one of LOG_LEVEL. is_public is accepted for compatibility only."""
    level = "{}".format(log_level)
    if _log_levels.get(level.lower(), 1) >= _log_levels.get(os.getenv('LOG_LEVEL', 'INFO').lower(), 1):
        print("[{}][{}] {}".format(level, datetime.now().isoformat(), message), file = sys.stderr)

def is_boolean(var):
    if isinstance(var, bool):
        return True

    bool_chars = ["true", "false", "ok", "ko", "yes", "no"]
    return var is not None and any(c == "{}".format(var).lower() for c in bool_chars)

def is_not_empty(var):
    if isinstance(var, bool):
        return var
    elif isinstance(var, (int, float)):
        return var != 0
    elif isinstance(var, (list, dict)):
        return len(var) > 0
    empty_chars = ["", "null", "nil", "false", "none", "undef", "undefined"]
    return var is not None and not any(c == "{}".format(var).lower() for c in empty_chars)

def is_empty(var):
    return not is_not_empty(var)

def is_true(var):
    if isinstance(var, bool):
        return var
    false_char = ["false", "ko", "no", "off"]
    return is_not_empty(var) and not any(c == "{}".format(var).lower() for c in false_char)

def is_false(var):
    return not is_true(var)

def is_empty_key(vdict, key):
    return is_empty(vdict) or key not in vdict or is_empty(vdict[key])

def is_not_empty_key(vdict, key):
    return not is_empty_key(vdict, key)

def del_key_if_exists(vdict, key):
    if is_not_empty_key(vdict, key):
        del vdict[key]

def is_numeric(var):
    if isinstance(var, (int, float)):
        return True

    return is_not_empty(var) and bool(re.match(r'^[0-9\.]+$', var))

def is_not_numeric(var):
    return not is_numeric(var)

def is_disabled(var):
    return is_empty(var) or "changeit" in var

def is_enabled(var):
    return not is_disabled(var)

def exists_entry(dictionary, key):
    return key in dictionary and is_not_empty(dictionary[key])

def safe_compare_entry(dictionary, key, expected_value):
    return exists_entry(dictionary, key) and is_not_empty(expected_value) and dictionary[key] == expected_value

def safe_contain_entry(dictionary, key, expected_contained_value):
    return exists_entry(dictionary, key) and is_not_empty(expected_contained_value) and expected_contained_value in dictionary[key]

def safe_get_entry(dictionary, key, default_value = None):
    return default_value if not exists_entry(dictionary, key) else dictionary[key]

def get_or_else(vdict, key, default):
    return default if is_empty_key(vdict, key) else vdict[key]

def is_response_ok(code):
    return code >= 200 and code < 400

def is_response_ko(code):
    return not is_response_ok(code)

def is_duration_valid(duration):
    return is_not_empty(duration) and duration != -1

def unbase64(encoded_data):
    decoded_content = base64.b64decode(encoded_data)
    return decoded_content.decode('utf-8')

def is_uuid(var):
    pattern = r'^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89a-bA-B][0-9a-f]{3}-[0-9a-f]{12}$'
    return bool(re.match(pattern, var))

def is_not_uuid(var):
    return not is_uuid(var)

def to_camel_case(name):
    return ''.join(word.title() if index_word > 0 else word for index_word, word in enumerate(name.split('_')))

def convert_dict_keys_to_camel_case(data):
    if isinstance(data, dict):
        return {to_camel_case(key): convert_dict_keys_to_camel_case(value) for key, value in data.items()}
    elif isinstance(data, list):
        return [convert_dict_keys_to_camel_case(item) for item in data]
    else:
        return data

def get_env_int(var_name, default = None):
    value = os.getenv(var_name)
    return int(value) if is_numeric(value) else default

def get_env_float(var_name, default = None):
    value = os.getenv(var_name)
    return float(value) if is_numeric(value) else default

def get_env_bool(var_name, default = None):
    return is_true(os.getenv(var_name, is_true(default)))

def sanitize_metric_name(name: str):
    return re.sub(_allowed_chars_metric_pattern, '_', name)

def sanitize_header_name(name: str) -> str:
    return '-'.join(word.capitalize() for word in name.split('-'))

def is_http_status_code(status_code: str) -> bool:
    if not isinstance(status_code, str) or len(status_code) != 3:
        return False
    if status_code.endswith('*'):
        try:
            first_two = int(status_code[:2])
            return 10 <= first_two <= 59
        except ValueError:
            return False
    try:
        status = int(status_code)
        return 100 <= status <= 599
    except ValueError:
        return False

def is_not_http_status_code(status_code: str) -> bool:
    return not is_http_status_code(status_code)

def is_json(data: str) -> bool:
    try:
        _json.loads(data)
        return True
    except (ValueError, TypeError):
        return False

def is_not_json(data: str) -> bool:
    return not is_json(data)

def compact(data: str, escape: bool = False) -> str | None:
    if is_not_json(data):
        return data

    compacted = _json.dumps(_json.loads(data), separators=(',', ':'))
    return compacted if not escape else compacted.replace('"', '\\"')

def parse_date(vdate, last_hour = False):
    if is_empty(vdate):
        return {
            'status': False,
            'value': None
        }

    if isinstance(vdate, dict):
        return vdate if 'status' in vdate and 'value' in vdate else {
            'status': False,
            'value': vdate
        }

    if isinstance(vdate, datetime):
        return {
            'status': True,
            'value': vdate
        }

    fdate = vdate.replace('/', '-')

    try:
        parsed_date = datetime.strptime(fdate, _date_hour_format_timezone)
    except ValueError:
        try:
            parsed_date = datetime.strptime(fdate, _date_hour_format_iso)
        except ValueError:
            try:
                parsed_date = datetime.strptime(fdate, _date_hour_format_space)
            except ValueError:
                try:
                    if is_true(last_hour):
                        parsed_date = datetime.strptime(f"{fdate}T23:59:59", _date_hour_format_iso)
                    else:
                        parsed_date = datetime.strptime(fdate, _simple_date_format)
                except ValueError:
                    parsed_date = None

    if is_not_empty(parsed_date):
        return {
            'status': True,
            'value': parsed_date
        }
    else:
        return {
            'status': False,
            'value': fdate
        }

def is_iso_date_valid(date):
    pattern = r'^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\+\d{2}:\d{2})?$'
    return bool(re.match(pattern, date))

def is_after(date_before, date_after):
    parsed_before = parse_date(date_before)
    parsed_after = parse_date(date_after)

    if is_false(parsed_before['status']) or is_false(parsed_after['status']):
        return False

    return parsed_after['value'] >= parsed_before['value']

def is_after_current_time(date):
    return is_after(time.strftime(_date_hour_format_iso, time.gmtime()), date)

def is_expired(date_str):
    if is_empty(date_str):
        return False

    current_date = datetime.now().date()
    expiration_date = datetime.strptime(date_str, "%Y-%m-%d").date()
    return current_date > expiration_date

def marshall_list_string(roles):
    if is_empty(roles):
        return ""

    if not isinstance(roles, list):
        return roles

    all_roles = ""
    for role in roles:
        all_roles = "{};{}".format(all_roles, role)

    return all_roles[1:] if is_not_empty(all_roles) else all_roles

def unmarshall_list_array(roles_str):
    if is_not_empty(roles_str) and isinstance(roles_str, list):
        return roles_str

    return re.split(r"\,|\;", roles_str) if is_not_empty(roles_str) else []

def generate_random_bytes(length):
    possible_characters = string.ascii_lowercase + string.digits
    random_character_list = [secrets.choice(possible_characters) for _ in range(length)]
    random_bytes = "".join(random_character_list)
    return random_bytes

def check_password(password):
    if len(password) < 8:
        return {
            'status': False,
            'i18n_code': 'password_too_short'
        }

    if re.search(r"\d", password) is None:
        return {
            'status': False,
            'i18n_code': 'password_no_number'
        }

    if re.search(r"[A-Z]", password) is None:
        return {
            'status': False,
            'i18n_code': 'password_no_upper'
        }

    if re.search(r"[a-z]", password) is None:
        return {
            'status': False,
            'i18n_code': 'password_no_lower'
        }

    if re.search(r"[ !#$%&'()*+, -./[\\\]^_`{|}~"+r'"]', password) is None:
        return {
            'status': False,
            'i18n_code': 'password_no_symbol'
        }

    return {
        'status': True
    }

def random_password(length):
    lower_chars = "abcdefghijklmnopqrstuvwxyz"
    upper_chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
    numbers = "1234567890"
    specials = "$!%+-, "

    random_first_part = ''.join(secrets.choice(lower_chars) for _ in range(math.ceil(length/3)))
    random_second_part = ''.join(secrets.choice(upper_chars) for _ in range(math.ceil(length/3)))
    random_third_part = ''.join(secrets.choice(numbers) for _ in range(math.ceil(length/3)))
    random_fourth_part = secrets.choice(specials)

    password = f"{random_first_part}{random_second_part}{random_third_part}{random_fourth_part}"
    password_list = list(password)
    secrets.SystemRandom().shuffle(password_list)

    return ''.join(password_list)

def is_email_valid(email):
    if is_empty(email):
        return False

    pattern = r'^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$'
    return re.match(pattern, email) is not None

def is_not_email_valid(email):
    return not is_email_valid(email)

def is_forbidden(var):
    forbidden_chars = ["'" , "\"", "&", ";", "|", "\\", "$"]
    return any(char in var for char in forbidden_chars)

_modules = {
    'http': ['HTTP_REQUEST_TIMEOUT', 'cwcloud_parse_response'],
    'logger': ['log_msg'],
    'common': [
        'is_boolean', 'is_not_empty', 'is_empty', 'is_true', 'is_false', 'is_empty_key',
        'is_not_empty_key', 'del_key_if_exists', 'is_numeric', 'is_not_numeric', 'is_disabled',
        'is_enabled', 'exists_entry', 'safe_compare_entry', 'safe_contain_entry', 'safe_get_entry',
        'get_or_else', 'is_response_ok', 'is_response_ko', 'is_duration_valid', 'unbase64',
        'is_uuid', 'is_not_uuid', 'to_camel_case', 'convert_dict_keys_to_camel_case', 'get_env_int',
        'get_env_float', 'get_env_bool', 'sanitize_metric_name', 'sanitize_header_name',
        'is_http_status_code', 'is_not_http_status_code'
    ],
    'json': [
        'is_json', 'is_not_json', 'compact'
    ],
    'date': [
        'parse_date', 'is_iso_date_valid', 'is_after',
        'is_after_current_time', 'is_expired'
    ],
    'list': [
        'marshall_list_string', 'unmarshall_list_array'
    ],
    'bytes_generator': [
        'generate_random_bytes'
    ],
    'security': [
        'check_password', 'random_password', 'is_email_valid', 'is_not_email_valid', 'is_forbidden'
    ],
}

__all__ = [name for names in _modules.values() for name in names]

for _module, _names in _modules.items():
    _submodule = ModuleType(f"{__name__}.{_module}")
    for _name in _names:
        setattr(_submodule, _name, globals()[_name])
    sys.modules[_submodule.__name__] = _submodule

def __getattr__(name):
    # "import utils.common" then "utils.common.is_empty"
    try:
        return sys.modules[f"{__name__}.{name}"]
    except KeyError:
        raise AttributeError(f"module {__name__!r} has no attribute {name!r}") from None
