"""Best-effort geolocation of a visitor IP (ported from uprodit's enrich.Geo).

ip-api.com first, ipinfo.io as a silent fallback, nothing when both fail: the
enrichment must never affect a request. It sends the visitor IP to a third party,
so it can be turned off with GEO_ENRICH_ENABLED=false."""

import ipaddress
import os

import requests

from utils.common import get_env_bool, is_not_empty

GEO_ENRICH_ENABLED = get_env_bool('GEO_ENRICH_ENABLED', True)
GEO_TIMEOUT = 5
IPINFO_TOKEN = os.getenv('IPINFO_TOKEN', '')


def _non_empty(info):
    return {k: v for k, v in info.items() if v not in (None, '', 0, 0.0)}


def _get_json(url, params = None):
    try:
        response = requests.get(url, params = params, headers = {'Accept': 'application/json'}, timeout = GEO_TIMEOUT)
        if response.status_code < 200 or response.status_code >= 300:
            return None
        return response.json()
    except (requests.RequestException, ValueError):
        return None


def _ipapi(ip):
    #? ip-api's free tier is HTTP only
    r = _get_json("http://ip-api.com/json/{}".format(ip), {'fields': 'status,country,countryCode,regionName,city,zip,lat,lon,timezone,isp,org,as'})
    if not isinstance(r, dict) or r.get('status') != 'success':
        return None
    return _non_empty({
        'source': 'ip-api.com',
        'country': r.get('country'),
        'countryCode': r.get('countryCode'),
        'region': r.get('regionName'),
        'city': r.get('city'),
        'zip': r.get('zip'),
        'timezone': r.get('timezone'),
        'isp': r.get('isp'),
        'org': r.get('org'),
        'asn': r.get('as'),
        'lat': r.get('lat'),
        'lon': r.get('lon'),
    })


def _ipinfo(ip):
    params = {'token': IPINFO_TOKEN} if is_not_empty(IPINFO_TOKEN) else None
    r = _get_json("https://ipinfo.io/{}/json".format(ip), params)
    if not isinstance(r, dict) or r.get('bogon') or (not r.get('country') and not r.get('city')):
        return None
    return _non_empty({
        'source': 'ipinfo.io',
        'country': r.get('country'),
        'countryCode': r.get('country'),
        'region': r.get('region'),
        'city': r.get('city'),
        'zip': r.get('postal'),
        'timezone': r.get('timezone'),
        'org': r.get('org'),
        'loc': r.get('loc'),
    })


def is_public_ip(ip):
    try:
        return ipaddress.ip_address(ip).is_global
    except ValueError:
        return False


def geolocate(ip):
    """The geo info of a public IP, or None (disabled, private IP, providers down)."""
    if not GEO_ENRICH_ENABLED or not is_public_ip(ip):
        return None
    return _ipapi(ip) or _ipinfo(ip)
