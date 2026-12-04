"""Allocate adjacent loopback ports for the native web and API test services."""
import errno
import secrets
import socket


def fixture_port():
    # Avoid Darwin's ephemeral client-port range: a concurrent outbound
    # connection can claim such a port between this probe and process launch.
    for _ in range(50):
        port = 20000 + secrets.randbelow(15000)
        with socket.socket() as web, socket.socket() as api:
            try:
                web.bind(("127.0.0.1", port))
                api.bind(("127.0.0.1", port + 1))
            except OSError as err:
                if err.errno == errno.EADDRINUSE:
                    continue
                raise
            return port
    raise RuntimeError("Could not allocate adjacent native verification ports")
