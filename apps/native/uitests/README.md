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

Use a disposable ARM64 Android emulator with a current system WebView. Install the debug APK from `mise run android:build`. Start the fixture above. The emulator must trust the fixture CA as a system CA before the app can connect. Use a writable Google APIs test image for this step; do not modify a phone or disable TLS verification in the app. An untrusted CA must show the offline screen.

Run the test with the emulator serial, fixture directory, and the primary and alternate HTTPS addresses from `QA_READY`:

```sh
uv run --script apps/native/uitests/android-smoke.py "$SERIAL" "$FIXTURE" "$PRIMARY" "$ALTERNATE"
```

The test clears app data on the emulator and signs in. It opens **Dex QA** from the **Bots** tab and sends a message to `faux/echo`. After a forced restart, it opens the chat from **Bots** again and checks the reply.

The fixture sets a marker cookie on the primary Chat document. After restart, the test checks that the primary WebView sends the marker. It switches ports and checks that the first alternate Chat document request does not send the marker. On each port, the test opens **Settings** > **General** and waits for **Bot defaults**. This confirms that the warm WebView can use the authenticated API after native navigation. The test then forgets the server and checks that a new connection requires sign-in. The script clears app data and removes the two ADB port forwards on exit. Stop the fixture and delete the test emulator after the run.

## Test iOS

Run `mise run apple:build`. Set `SIM_APP` to the resulting iOS Simulator
`Dex.app` path. In a second terminal, pass that path and the fixture values to
the runner:

```sh
mise exec -- bash apps/native/uitests/run-ios.sh \
  "${SIM_APP:?Set the simulator app path}" \
  "$fixture_dir" "$primary" "$alternate" "$no_token" "$navigation" \
  .local/apple-v1/qa/ios
```

The runner makes and deletes its own simulator. It tests TLS before it adds the QA root to that simulator. Between independent cases it resets the simulator Keychain and adds the QA root again. It does not change host trust. Use `QA_SIM_RUNTIME` and `QA_SIM_DEVICE_TYPE` if the default iOS 26.5 runtime or iPhone 17 type is not available. Set `QA_IOS_ONLY=attachment` before the command to run only the native Files picker and attachment test. The runner adds a test image to the Documents folder of a disposable simulator copy.

Set `QA_IOS_ONLY=native` to run the background catch-up, workspace switch, and external navigation cases. Set `QA_IOS_ONLY=switch` to check only native sign-in and the workspace switcher in the **Settings** tab. After sign-in and after relaunch, the test opens **Dex QA** from **Bots**. To switch workspaces from chat, it taps **Back**, then **Settings**, then **Switch Workspace**. The test also checks that a different port requires sign-in and that forgetting a server clears its login.

Set `QA_IOS_ONLY=focus` to check chat input in the app and in Safari. Both clients sign in to the primary HTTPS fixture and open a chat with an existing reply. The tests check the input and Send button while typing and after the reply. Both clients send with the keyboard open.

The runner keeps test summaries and selected screenshots. It keeps the token, raw result bundles and temporary signing files out of the output directory. Use a new output directory for each run.

## Test macOS

Keep the fixture running and leave the default port `8787` free. In a second terminal, run:

```sh
mise exec -- bash apps/native/uitests/run-macos.sh \
  "$local_url" .local/apple-v1/qa/macos
```

The runner stops if port `8787` is in use. It builds an ad hoc app with a new bundle ID and launches it with a temporary home. Its proxy holds port `8787`, first returns `503`, then lets Retry reach the local echo fixture. The host must already allow XCTest UI automation. If XCUI cannot start, keep the failure log and do not change system settings for this check.

## Check Apple chat HTML preview

Run the focused real WebKit tests from `apps/native`. Use a dedicated iOS 26.5
simulator, or another iOS simulator with version 18.4 or later:

```sh
mise exec -- go tool nsgo test -target macos -run '^TestUserAppleHTMLPreview' ./internal/webview
mise exec -- go tool nsgo test -target ios_simulator -device "$QA_UDID" -run '^TestUserAppleHTMLPreview' ./internal/webview
```

These tests start their own loopback fixtures. They check the rendered chart,
read-only session isolation, and native hit testing before and after clipping,
hiding, and detaching the slot. They do not send system mouse or touch input.
For the full App check, use the `Preview HTML` button in the `Artifact: <name>`
region. The region `Native HTML preview` marks the mounted slot; wait for the
fixture heading and enabled chart button in the sibling WebKit view before
interacting. Scroll until `Jump to latest` appears, open and dismiss `Set model`,
and verify that the nearby controls and visible chart button still work. On
iOS, pinch or pan the zoomed page and restore its normal scale. The preview
must stop intercepting input while zoomed and return without reopening it.
