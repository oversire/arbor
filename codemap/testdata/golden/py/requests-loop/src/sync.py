import requests
from requests import Session

BASE = "https://api.example.test"


def sync_all(ids):
    """Fetch each record one by one."""
    out = []
    for i in ids:
        out.append(requests.get(BASE + "/records/" + str(i)))
    return out


def fetch_once(url):
    with Session() as s:
        return s.get(url, timeout=5)
