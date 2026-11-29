# Site CA certificates

Put your organisation's CA certificates here, PEM-encoded, one per file, named
`*.crt` (for example `internal-root.crt`). `scripts/build-images.sh` builds them into
every session image, so code in a session trusts your internal servers: package
mirrors, Git, databases and APIs behind the internal CA.

Python 3.13 and newer (the JupyterLab image) reject a CA certificate without a key
usage extension ("CA cert does not include key usage extension"). Check yours with
`openssl x509 -in internal-root.crt -noout -ext keyUsage`: it should list
"Certificate Sign". Most CAs have it; a hand-made test CA often doesn't.

A CA certificate is public, so committing it is fine. Never put a private key here.
With no `*.crt` files, the images trust only the public CAs their base image trusts.
