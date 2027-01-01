import ssl, urllib.request

ctx = ssl._create_unverified_context()
ctx.set_ciphers("DEFAULT:@SECLEVEL=0")
for u in (
    "https://127.0.0.1:18443/readyz",
    "https://127.0.0.1:18767/admin/health",
):
    try:
        r = urllib.request.urlopen(u, context=ctx, timeout=5)
        print(u, r.status, r.read(300))
    except Exception as e:
        print(u, "ERR", repr(e))
