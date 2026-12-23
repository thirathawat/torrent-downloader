# Security policy

## Supported versions

Security fixes apply to the latest version only.

## Report a vulnerability

Don't open a public issue for a security vulnerability. Instead,
[report it privately on GitHub][report]. In the report, include the following
information:

*   The version that you use.
*   The steps to reproduce the problem.
*   What an attacker can do.

Torrents, magnet links, trackers, and peers aren't trusted. Report any way in
which they can do the following:

*   Write outside the directory of the `-dir` option, or change files there that
    don't belong to a download.
*   Make the command save content that doesn't match the hashes in the torrent.
*   Run code, or control the terminal.

The command doesn't encrypt connections to peers or hide your IP address, as
described in [Limitations](README.md#limitations). Reports about the lack of these
features aren't treated as vulnerabilities. A hash shows that content belongs to a
torrent, not that it's harmless.

[report]: https://github.com/thirathawat/torrent-downloader/security/advisories/new
