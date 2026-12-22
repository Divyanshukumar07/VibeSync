# Milestone 2B.2A — Playback protocol

Use the existing authenticated `/api/live` WebSocket (or `/api/desktop/live` for a native guest). After the initial authentication frame, send JSON commands:

| action | additional fields |
| --- | --- |
| `play`, `pause` | `movieId` from the current snapshot |
| `seek` | `movieId`, `position` (absolute seconds) |
| `skip` | `movieId`, `position` (signed relative seconds) |
| `control-all` | `allowed` (boolean, host only) |
| `control-member` | `id` (admitted participant ID), `allowed` (true, false, or null to inherit the default; host only) |

Admitted snapshots include `control.allowed` and `control.everyone`. Host snapshots also include explicit individual `control.overrides` keyed by participant ID when present. The default grants control only to the host. Individual overrides persist through reconnect and take precedence over the default. The host always retains control.

When a movie is selected, snapshots also include `playback` with `movieId`, `playing`, `position` (seconds at the anchor), `updatedAt` (server Unix milliseconds), and `revision`. Estimate the playing position as `position + max(0, estimatedServerNowMs - updatedAt)/1000`. Paused position is fixed. Clients must estimate the server clock offset in the future UI milestone. The server serializes commands under the room lock. Each accepted playback mutation increments revision, and replacement initializes a paused timeline with a new movie ID and revision. The existing snapshot channel wakes subscribers immediately and may coalesce intermediate states. Late joiners and reconnecting clients receive the latest anchor. Pending participants receive neither playback nor control metadata.

Invalid, unauthorized, stale-movie and rate-limited commands leave state unchanged. They are silently ignored on the socket. The playback command quota is 120/minute per source IP. Use snapshots as authoritative state. The desktop guest adapter forwards only movie commands. Permission management requires the direct owner's authenticated socket. Playback state and overrides disappear when the room ends.

Backend limitations: the server does not know the media duration or decoder readiness. Seek and skip values must be finite and bounded, and negative resulting positions clamp to zero for skip. End-of-media detection and clock calibration require the player integration. The existing UI still performs independent local playback. The backend uses the host wall clock for anchors; clock adjustments can affect timeline estimates. No periodic playback snapshot timer is required.
