# torrent-downloader

[![CI][ci-badge]][ci]
[![License: MIT][license-badge]](LICENSE)

`torrent-downloader` is a command that downloads the files of a torrent. It takes
a torrent file or a magnet link, downloads from many peers at the same time, and
continues where it stopped if you interrupt it. It's written in Go and uses only
the standard library.

The command only downloads. It doesn't share anything with other peers, neither
during a download nor afterwards. For what else it leaves out, see
[Limitations](#limitations).

## Before you begin

Install [Go](https://go.dev/doc/install) 1.27.5 or later on Linux or macOS.

## Get started

1.  Install the command:

    ```sh
    go install github.com/thirathawat/torrent-downloader@latest
    ```

    Go installs it in `$(go env GOPATH)/bin` unless you set `GOBIN`. Make sure
    that the directory is in your `PATH`.

1.  Optional: See which files a torrent has. Replace `album.torrent` with the path
    of your torrent file:

    ```sh
    torrent-downloader -list album.torrent
    ```

    The output has the size in bytes and the path of each file:

    ```none
    31457280	album/disc 1/first.flac
    12345	album/notes.txt
    ```

1.  Download the files to the `downloads` directory:

    ```sh
    torrent-downloader -dir downloads album.torrent
    ```

    In a terminal, the command shows its progress. When the download is complete,
    the output is the following:

    ```none
    Saved downloads/album
    ```

To download from a magnet link, enter the link in quotation marks instead of the
file. Otherwise, the shell interprets the `&` characters in the link:

```sh
torrent-downloader -dir downloads "magnet:?xt=urn:btih:HASH&tr=TRACKER"
```

## Continue a download

To stop a download, press Control+C. To continue it, run the same command again.

Until all files are complete, the name of the file or directory ends in `.part`.
When the command starts, it compares the content with the hashes in the torrent,
and downloads only what's missing or damaged.

What the command does depends on what's in the directory:

| Name in the directory | Result |
| --- | --- |
| Neither `album` nor `album.part` | Downloads everything |
| `album.part` | Downloads what's missing. If a file is larger than in the torrent, reports an error and changes nothing |
| `album` with the right content | Reports that the download is complete |
| `album` with other content | Reports an error and changes nothing |

The command assumes that `album.part` is an earlier download of the same torrent,
and overwrites content that doesn't match. If you download another torrent with
the same name, use another directory.

## Options

The command accepts the following options, which come before the torrent:

| Option | Default | Description |
| --- | --- | --- |
| `-dir` | The current directory | Directory for the files. The command creates it if it's missing |
| `-list` | Off | Prints the size in bytes and the path of each file, without downloading |

The exit status is 0 after success, 1 after an error, 2 if the
arguments are wrong, and 130 after Control+C.

## Limitations

*   The command doesn't upload. Some peers and private trackers limit or block
    clients that don't share.
*   The command finds peers only through HTTP and UDP trackers. It doesn't use the
    distributed hash table (DHT), so torrents and magnet links without a tracker
    don't work.
*   Connections to peers aren't encrypted, and peers see your IP address. Peers that
    accept only encrypted connections don't work.
*   Torrents that support only version 2 of the BitTorrent protocol don't work.
    Those that support both versions do.
*   The command always downloads all files of a torrent.
*   If all peers disappear, the command keeps waiting for new ones until you stop
    it.
*   A magnet link doesn't describe the files, so the command gets that from peers
    each time that it starts.
*   The name of the torrent must be at least 5 bytes shorter than the file system
    allows, because of the `.part` suffix.
*   The command doesn't run on Windows.

## Contribute

To report a bug or suggest a change, [open an issue][issues]. To work on the code,
see [Contribute to torrent-downloader](CONTRIBUTING.md). To report a
vulnerability, follow the [security policy](SECURITY.md).

Download only what you have the right to.

## License

This project is available under the [MIT License](LICENSE).

[ci]: https://github.com/thirathawat/torrent-downloader/actions/workflows/ci.yml
[ci-badge]: https://github.com/thirathawat/torrent-downloader/actions/workflows/ci.yml/badge.svg?branch=main
[issues]: https://github.com/thirathawat/torrent-downloader/issues
[license-badge]: https://img.shields.io/badge/license-MIT-blue.svg
