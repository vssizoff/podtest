import runpy
import sys

from fastapi.testclient import TestClient


def main():
    app = runpy.run_path(sys.argv[1])["app"]
    with TestClient(app) as client:
        ping = client.get("/ping", follow_redirects=False)
        missing = client.get("/missing", follow_redirects=False)
        if ping.status_code == 200 and ping.content == b"pong" and missing.status_code == 404:
            print("ping-ok")


if __name__ == "__main__":
    main()
