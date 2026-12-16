# Native UI acceptance

Use only the QA fixture. Do not point the tests at an installed Dex instance.
For Apple checks, use an Apple silicon Mac with Xcode, an iOS Simulator runtime,
and XcodeGen. The shared fixture also needs Caddy, OpenSSL, jq, and the project tools.

## Start the fixture

From the repository root, run:

```sh
mise exec -- bash apps/native/uitests/fixture.sh
```

Wait for `QA_READY`. Keep the process running. The process prints its temporary directory and five app-facing URLs. It does not print the QA token or certificate keys. Stop the process with Control-C to remove its data, keys and temporary homes.

The two Dex processes use fresh data and `faux/echo`. The token process uses `--require-token --stored-token`. Caddy adds `Secure` to `dex_session` on the HTTPS routes. The fixture checks the unauthenticated health status at the upstream and the proxies. The navigation origin serves a small QA page at `/settings/general`. It uses the authenticated Dex upstream for the API.

## Android emulator

Use a disposable ARM64 Android emulator with a current system WebView. Install the debug APK from `mise run build android`. Start the fixture above. The emulator must trust the fixture CA as a system CA before the app can connect. Use a writable Google APIs test image for this step; do not modify a phone or disable TLS verification in the app. An untrusted CA must show the offline screen.

Run the test with the emulator serial, fixture directory, and the primary and alternate HTTPS addresses from `QA_READY`:

```sh
uv run --script apps/native/uitests/android-smoke.py "$SERIAL" "$FIXTURE" "$PRIMARY" "$ALTERNATE"
```

The test clears app data on the emulator and signs in. It opens **Dex QA** from the **Bots** tab and sends a message to `faux/echo`. After a forced restart, it checks that the chat opens directly and checks the reply.

The fixture sets a marker cookie on the primary Chat document. After restart, the test checks that the primary WebView sends the marker. It switches ports and checks that the first alternate Chat document request does not send the marker. On each port, the test opens **Settings** > **General** and waits for **Bot defaults**. This confirms that the warm WebView can use the authenticated API after native navigation. The test then forgets the server and checks that a new connection requires sign-in. The script clears app data and removes the two ADB port forwards on exit. Stop the fixture and delete the test emulator after the run.

## Test iOS

Run `mise run build apple`. Set `SIM_APP` to the resulting iOS Simulator
`Dex.app` path. In a second terminal, pass that path and the fixture values to
the runner:

```sh
mise exec -- bash apps/native/uitests/run-ios.sh \
  "${SIM_APP:?Set the simulator app path}" \
  "$fixture_dir" "$primary" "$alternate" "$no_token" "$navigation" \
  .local/apple-v1/qa/ios
```

The runner makes and deletes its own simulator. It tests TLS before it adds the QA root to that simulator. Between independent cases it resets the simulator Keychain and adds the QA root again. It does not change host trust. Use `QA_SIM_RUNTIME` and `QA_SIM_DEVICE_TYPE` if the default iOS 26.5 runtime or iPhone 17 type is not available. Set `QA_IOS_ONLY=attachment` before the command to run only the native Files picker and attachment test. The runner adds a test image to the Documents folder of a disposable simulator copy.

Set `QA_IOS_ONLY=native` to run the background catch-up, workspace switch, and external navigation cases. Set `QA_IOS_ONLY=switch` to check only native sign-in and the workspace switcher in the **Settings** tab. After sign-in, the test opens **Dex QA** from **Bots**. After relaunch, it checks that the chat opens directly. To switch workspaces from chat, it taps **Back**, then **Settings**, then **Switch Workspace**. The test also checks that a different port requires sign-in and that forgetting a server clears its login.

Set `QA_IOS_ONLY=focus` to check chat input in the app and in Safari. Both clients sign in to the primary HTTPS fixture and open a chat with an existing reply. The tests check the input and Send button while typing and after the reply. Both clients send with the keyboard open.

The runner keeps test summaries and selected screenshots. It keeps the token, raw result bundles and temporary signing files out of the output directory. Use a new output directory for each run.

## Test macOS

Keep the fixture running and leave the default port `8787` free. In a second terminal, run:

```sh
mise exec -- bash apps/native/uitests/run-macos.sh \
  "$local_url" .local/apple-v1/qa/macos
```

The runner stops if port `8787` is in use. It builds an ad hoc app with a new bundle ID and launches it with a temporary home. Its proxy holds port `8787`, first returns `503`, then lets Retry reach the local echo fixture. The host must already allow XCTest UI automation. If XCUI cannot start, keep the failure log and do not change system settings for this check.
