import urllib.request

for endpoint in (
    'http://127.0.0.1:18443/api/health',
    'http://127.0.0.1:18767/api/health',
    'http://127.0.0.1:18767/api/client/server-clock',
):
    try:
        response = urllib.request.urlopen(endpoint, timeout=3)
        print(endpoint, response.status, response.read(2048).decode('utf-8', 'replace'))
    except Exception as error:
        print(endpoint, type(error).__name__, error)
