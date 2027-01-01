import urllib.request
for u in ("http://127.0.0.1:18443/readyz", "http://127.0.0.1:18767/admin/health"):
    try:
        r = urllib.request.urlopen(u, timeout=5)
        print(u, r.status, r.read(300))
    except Exception as e:
        print(u, "ERR", repr(e))
