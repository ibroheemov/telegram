# Jamgram

A messenger built on the open-source Telegram Android app with its own backend.

- `android/` - the Android app, a fork of [Telegram for Android](https://github.com/DrKLO/Telegram) (GPL-2.0). The Jamgram code is in `android/TMessagesProj/src/main/java/org/telegram/jamgram/`.
- `server/` - the Go backend the app talks to. See `server/README.md`.

## Building the app

```bash
git submodule update --init
cd android
./gradlew :TMessagesProj_App:assembleAfatDebug -PjamgramBaseUrl=https://your-server.example
```

Use a JDK 17-21 (for example Android Studio's bundled JDK).

## Running the server

```bash
cd server
make db && make run
```
