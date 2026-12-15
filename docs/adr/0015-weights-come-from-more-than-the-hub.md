# Weights come from more than the hub, checked against a lock in the Cookbook

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

`vesta install` fetches a recipe's weights from the sources `host.json` orders (`hf`, `http`, `peers`, `torrent`; the
hub alone when unset), each file from the first that sends bytes with the listed hash. A source other than the hub is
only used for a revision in the Cookbook's weights lock, `vesta/weights.lock.json`: every file of the pinned revision
with its sha256, taken from the hub by `vesta cookbook lock` while it answers, and the extra sources (a magnet, an http
template) the revision may be had from. The lock, not the source, says which bytes are right, and with a revision in it
an install does not ask the hub for the tree. The torrent source runs `aria2c` as a subprocess, downloads only the
selected files into a staging directory, hashes them against the lock before they move into place, and never seeds.
Peers serve their verified files to each other only when `serve_weights` is set.

This reverses a "considered option" of [ADR 0010](0010-llos-fetches-pinned-weights-into-its-store.md): per-file hashes
in the Cookbook. A commit pins a large file only as a pointer, so its hash is what the hub lists for it; once the hub may
be down, gone or blocked, a mirror's bytes need a hash that did not come from the mirror.

## Considered options

- Trust a torrent catalog's own hashes (Pirate Face, OpenFace): a catalog can map a repo to someone else's files, and the
  piece hashes of a torrent only prove the bytes are that torrent's. A catalog's hashes are compared with the lock's,
  never used in place of them.
- anacrolix/torrent embedded in the daemon: pure Go, but it puts a listen port and DHT in the process that controls the
  cards; aria2c in a subprocess keeps that out, and sits behind the same `source` interface if it has to be swapped.
- libtorrent (cgo, breaks `CGO_ENABLED=0` and ADR 0004's single binary), transmission or qBittorrent (a second daemon with
  files kept where it wants them).
- Web seeds: a metadata-only torrent carries none, and the ones the catalogs list redirect to plain-HTTP hosts. The
  torrent source reads peers, DHT and the magnet's trackers only.
- Seeding what a Host installed: redistributes weights, which a license may forbid, and exposes the Host's address.

## Consequences

An install with a locked revision survives the hub being down; one without is unchanged. About half of the Registry's pins
have a torrent today, mostly with one or two seeders (measured 2026-12-11), so `peers` and `http` matter as much as
`torrent`. Neither catalog signs its hashes (OpenFace's witnesses sign its manifests, which `vesta` does not check): the
first lock still trusts the hub, or whoever the Cookbook's git history trusts. Peers and trackers see the Host's address
during a torrent download.
