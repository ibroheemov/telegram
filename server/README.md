# Jamgram server

Go backend for the Jamgram messenger. Implemented: email-code login, sessions, profile, 1:1 and group messaging with read receipts, offline sync and realtime push.

## Run locally

```bash
make db      # PostgreSQL via docker compose (port 5433)
make run     # server on :8080, migrations run at startup, login code is always 12345
make test    # integration tests against the separate jamgram_test database (they TRUNCATE it)
```

In dev the code is logged instead of emailed. Outside dev (`JAMGRAM_ENV=prod`) `JWT_SECRET` and SMTP settings are required.

## API (v1)

Errors are `{"error": {"code": "...", "message": "..."}}`.

| Method | Path | Auth | Body | Result |
|---|---|---|---|---|
| POST | `/v1/auth/send-code` | - | `{email}` | `{code_length, expires_in}` |
| POST | `/v1/auth/sign-in` | - | `{email, code, device?}` | `{user, is_new, access_token, refresh_token, expires_in}` |
| POST | `/v1/auth/refresh` | - | `{refresh_token}` | new tokens (old refresh token is invalidated) |
| POST | `/v1/auth/logout` | Bearer | - | 204, revokes the session |
| GET | `/v1/me` | Bearer | - | user |
| PATCH | `/v1/me` | Bearer | `{first_name?, last_name?, username?, bio?}` | user |
| GET | `/v1/users/search?q=` | Bearer | - | users whose username starts with `q` (2-32 chars) |
| GET | `/v1/users?ids=1,2` | Bearer | - | public users (no email) |
| GET | `/v1/contacts` | Bearer | - | users you have a private chat with |
| GET | `/v1/chats?ids=1,2` | Bearer | - | group objects for groups you belong to (including ones you left) |
| POST | `/v1/groups` | Bearer | `{title, user_ids}` | `{chat, message, pts, users}`; needs at least one other member, max 200 |
| GET | `/v1/groups/{id}` | Bearer | - | `{chat, members, users}`; active members only |
| PATCH | `/v1/groups/{id}` | Bearer | `{title}` | any member may rename |
| POST | `/v1/groups/{id}/members` | Bearer | `{user_id}` | any member may add |
| DELETE | `/v1/groups/{id}/members/{user_id}` | Bearer | - | anyone may remove themselves (leave); only the creator removes others |
| PATCH | `/v1/messages/{id}` | Bearer | `{text}` | edit your own text message; `id` is your mailbox id |
| POST | `/v1/messages/delete` | Bearer | `{ids, revoke}` | delete by your mailbox ids; `revoke` removes them for everyone (own text messages only) |
| POST | `/v1/typing` | Bearer | `{peer, action:"typing"\|"cancel"}` | ephemeral; repeats faster than once a second are dropped |
| POST | `/v1/presence` | Bearer | `{online}` | foreground/background switch for the calling session |
| POST | `/v1/devices` | Bearer | `{token, platform:"fcm"}` | register a push token; removed on logout |
| GET | `/v1/dialogs?limit=` | Bearer | - | `{dialogs, users, state}` newest first, with unread and read markers |
| GET | `/v1/messages?peer_type=user&peer_id=&offset_id=&limit=` | Bearer | - | history, newest first; `offset_id` pages to older messages |
| POST | `/v1/messages` | Bearer | `{peer:{type:"user"\|"chat",id}, text, random_id}` | `{message, pts, duplicate}`; resending the same `random_id` is idempotent |
| POST | `/v1/messages/read` | Bearer | `{peer, max_id}` | `{pts, advanced}` |
| GET | `/v1/updates/state` | Bearer | - | `{pts, date}` |
| GET | `/v1/updates/difference?pts=&limit=` | Bearer | - | events after `pts`: `{events, users, has_more, state}` |
| GET | `/v1/ws` | Bearer header or `?token=` | - | WebSocket; pushes `hello`, `new_message`, `edit_message`, `delete_messages`, `read_inbox`, `read_outbox` (all carry `pts`) plus ephemeral `typing` and `presence` |
| GET | `/healthz` | - | - | `{status: "ok"}` |

### Sync model

Every user has one counter (`pts`). Each message and read event advances it for each affected user, and a message's id for a user *is* the counter value at that moment (so ids increase per user but have gaps). Clients keep their last `pts` and call `updates/difference` after a reconnect. Pushes skip the session that made the request, since that session already got the result in the HTTP response.

Group changes (create, add, remove, rename) are stored as service messages, so they sync and push like any other message. A removed member still gets the message that removes them, keeps read access to what they already received, and receives nothing afterwards. Members who join later do not see earlier messages, because a message is only delivered to the members present when it is sent. Service messages do not count as unread. Pushes and `difference` responses carry the group objects (`chats`) they mention.

### Presence, typing and push

A user is online while at least one of their connections is in the foreground (`/v1/presence`). Everyone who shares an active chat with them and is connected gets a `presence` event when that flips, and user objects carry `online` and `last_seen`. There are no privacy settings: anyone you share a chat with can see it.

When a text message arrives for someone with no live connection, the server sends a data-only `{"type":"sync"}` push to their registered devices; the client reconnects, syncs and shows the notification. Without `FCM_CREDENTIALS_FILE` (a Firebase service-account JSON) pushes are only logged. The FCM sender is covered by a test against a fake Google endpoint but has not been run against real Firebase.

`go run ./cmd/devws -token <access token>` connects as a user and prints every event, which is handy for making someone show as online while testing.

The realtime hub is in memory, so it supports a single server instance.

Limits: 5 codes per email per hour, 5 wrong attempts per code, codes valid 10 minutes, access tokens 15 minutes, refresh tokens 90 days.

## Photos

- `POST /v1/media/photos` — raw JPEG/PNG body (max 20 MB) → `{id,width,height,size}`.
- `POST /v1/messages` accepts `"media":{"photo_id":<id>}`; text becomes the caption (max 1024, may be empty).
- `GET /v1/media/{id}` — the uploader or anyone holding a message with the photo (Range supported); others get 404.
- Storage: `STORAGE_DRIVER=local|s3` (see `.env.example`); `docker compose up minio` provides a local S3.

## Avatars, files, video, reactions

- `PUT /v1/me/avatar` / `DELETE /v1/me/avatar` and `PUT|DELETE /v1/groups/{id}/avatar` with `{"photo_id": n}` (an uploaded photo you own). Users and groups carry `avatar_id`; any signed-in user can fetch an avatar. Group photo changes are service messages (`chat_edit_photo`).
- `POST /v1/media/files?kind=video|document&name=&mime=&duration=&w=&h=&thumb_id=` streams a raw body (needs Content-Length, limit `MAX_UPLOAD_MB`, default 100). Messages carry `media.type` `video`/`document` with `name`, `mime`, `duration`, `thumb_id`. `GET /v1/media/{id}` supports Range; `GET /v1/media/{id}/thumb` serves the preview.
- `PUT /v1/messages/{id}/reaction` `{"emoji": "👍"}` / `DELETE` (one reaction per person; set is `store.AllowedReactions`). Messages carry `reactions: [{emoji,count,chosen}]`; changes arrive as `message_reactions` events (also in getDifference).

## Calls (1:1 voice)

Signaling only; audio flows peer-to-peer through the client's own tgcalls library, relayed by coturn (`docker compose up turn`; set `TURN_HOST`, `TURN_PORT`, `TURN_SECRET`). The server relays opaque key-exchange values, so it never has the call key.

- `GET /v1/calls/config` → DH parameters (`g`, `p`, `version`, `random`).
- `POST /v1/calls` `{user_id, g_a_hash, protocol, video}`; then `POST /v1/calls/{id}/received|accept|confirm|discard|signal`, `GET /v1/calls/{id}`.
- Events on the WebSocket: `call` (with `users`) and `call_signal`. A device that connects while a call rings for it gets the `call` event immediately, and an offline callee is woken with an FCM `type=call` push.
- `accept` picks one library version both apps support; `confirm` returns per-user time-limited TURN credentials (coturn `use-auth-secret`).
- When a call ends, both parties get a `phone_call` service message (reason, duration).
- Open UDP 3478 and 49160-49200 on the VPS for coturn.
