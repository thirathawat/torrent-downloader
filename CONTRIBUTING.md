# Contribute to torrent-downloader

Bug reports, suggestions, and pull requests are welcome. Before you start a
large change, [open an issue][issues] to discuss it.

## Set up the project

1.  Install the following tools on Linux or macOS:

    *   [Go](https://go.dev/doc/install), at the version in [`go.mod`](go.mod)
        or later.
    *   [golangci-lint][golangci-lint], at the version in
        [`ci.yml`](.github/workflows/ci.yml).
    *   `make`. On Linux, also install a C compiler, which the race detector in
        `make test` needs.

1.  Clone the repository:

    ```sh
    git clone https://github.com/thirathawat/torrent-downloader.git
    cd torrent-downloader
    ```

## Code layout

The following table describes the packages:

| Package | Responsibility |
| --- | --- |
| `main` | Reads the options, connects the other parts, and shows the progress |
| `internal/bencode` | Reads and writes [Bencode][bep-3], the format of torrent files |
| `internal/metainfo` | Reads torrent files and [magnet links][bep-9], and checks file names |
| `internal/tracker` | Asks HTTP and [UDP][bep-15] trackers for peers |
| `internal/peer` | Gets pieces and the description of a torrent from one peer |
| `internal/storage` | Saves pieces to files, and finds those of an earlier download |
| `internal/download` | Decides which peer downloads which piece |
| `internal/swarmtest` | Runs trackers and peers for tests |

Only `main` and `internal/download` connect the packages with each other. The
others depend at most on `internal/bencode` and `internal/metainfo`.

Each peer has its own goroutine, so a slow peer doesn't delay the others. Torrents,
trackers, and peers aren't trusted: check their data, and limit the memory and the
time that they can use.

## Make a change

1.  Add a test that fails without your change. Tests must not use the internet.
1.  Make the change. Use only the standard library.
1.  If the behavior or an option changes, update the [README](README.md).
1.  Run the same checks as CI:

    ```sh
    make test
    make lint
    make vuln
    ```

1.  Open a pull request that explains what changes and why.

[bep-3]: https://www.bittorrent.org/beps/bep_0003.html
[bep-9]: https://www.bittorrent.org/beps/bep_0009.html
[bep-15]: https://www.bittorrent.org/beps/bep_0015.html
[golangci-lint]: https://golangci-lint.run/docs/welcome/install/
[issues]: https://github.com/thirathawat/torrent-downloader/issues
