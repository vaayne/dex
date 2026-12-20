# T-128 MacMini checks

Use a separate worktree for each slice. Keep the primary checkout, installed
app, production data, service and LaunchAgent unchanged. Never reuse a
signed-in device. The [UI fixture](../../apps/native/uitests/README.md)
creates disposable homes, two loopback servers, a QA-only token and a CA.
Keep the token, keys, result bundles and raw logs out of screenshots and PRs.

## Prepare

From the isolated repository root, run `mise run install web` and
`mise run build apple`. Check that XcodeGen, Caddy, jq and OpenSSL are on
PATH. Use the actual Caddy executable directory before mise shims. The
macOS runner invokes Caddy with an empty environment and a temporary HOME.

Run `mise exec -- bash apps/native/uitests/fixture.sh` in a separate terminal.
Wait for `QA_READY`. Set the following shell variables from its output.
Keep the fixture running until you finish all clients.

| Variable               | Output                       |
| ---------------------- | ---------------------------- |
| `fixture`, `local_url` | Fixture, Local               |
| `primary`, `alternate` | TLS primary, TLS alternate   |
| `open`, `navigation`   | TLS no token, TLS navigation |

Create one Session, one Ready Task and one HTML Artifact in the QA workspace.
For an empty fixture, use the Web UI to create the Task. In a separate
Session with the built-in faux tool provider, publish a small HTML file from
the QA Bot workspace. Use the same Session on each client. Keep the default
Bot on faux echo for the standard smoke tests.

## Launch each client

**Browsers.** Open `$local_url/b/default` in a clean browser context at
1440 × 900. Repeat at 390 × 844 with touch input. Keep the browser user
agent. Capture the stock baseline with `mise run dev:screenshots -- .local/base`
on the base and `mise run dev:screenshots -- .local/head .local/base` on
the change. Use Bash 4.4 or later. Bash 3.2 stops on the empty mode array.
For the S1 default mode, a temporary copy of that task omitted the empty
mode argument. Use a separate QA data directory for each run.

**Mac.** Check that the screen is unlocked and port 8787 is free. If the
port is busy, stop this check. Do not stop the listener. Run the following
command for the disposable bundle and home.

```sh
mise exec -- bash apps/native/uitests/run-macos.sh "$local_url" .local/s1/mac
```

The proxy on 8787 connects to the QA workspace. For Finder, use a local
workspace inside the isolated app. Check that Finder selects the requested
Version. Switch to the remote QA workspace for the unavailable case.
Check notification delivery and the system OAuth callback with test accounts.
Do not change host permissions if XCTest cannot start.

**iOS Simulator.** Check available runtimes with `xcrun simctl list runtimes`
and device types with `xcrun simctl list devicetypes`. These values select
the runtime installed on the S1 machine. The runner creates and deletes
each test device. The switch smoke assumes phone controls. For the tablet
flow, use the docked sidebar and the Board breadcrumb.

```sh
app=$(find .local/apple-v1/build/dev -path '*ios_simulator/Dex.app' -print -quit)
export QA_SIM_RUNTIME=com.apple.CoreSimulator.SimRuntime.iOS-26-3
mise exec -- bash apps/native/uitests/run-ios.sh "$app" "$fixture" "$primary" "$alternate" "$open" "$navigation" .local/s1/iphone
QA_SIM_DEVICE_TYPE=com.apple.CoreSimulator.SimDeviceType.iPad-Pro-11-inch-M5-12GB QA_IOS_ONLY=switch \
  mise exec -- bash apps/native/uitests/run-ios.sh "$app" "$fixture" "$primary" "$alternate" "$open" "$navigation" .local/s1/ipad
```

**Android.** Set ANDROID_HOME to an SDK with platform 35 and build tools
35.0.0. Use a disposable ARM64 Google APIs phone AVD, then a tablet AVD.
Use a writable system image and trust only the fixture CA on those emulators.
Follow the [Android steps](../../apps/native/uitests/README.md#android-emulator).
Verify the serial with `adb devices`. The smoke clears app data.

```sh
mise run build android
emulator -avd "$avd" -writable-system -no-snapshot
# In a second terminal, after the test emulator boots and trusts the QA CA
adb -s "$serial" install .local/android/Dex-android_arm64.apk
uv run --script apps/native/uitests/android-smoke.py "$serial" "$fixture" "$primary" "$alternate"
```

## Record the result

Run the [slice matrix](t128-shell-refactor-plan.md#60-macmini-real-ui-verification-every-slice)
in addition to each smoke test. Use a separate run for the manual steps.
Open a Bot and a Session. Open Board and the Task. Record the route before
Back and after each Back. Report a missing Back control. A Task detail route
does not verify dismissal of an overlay. On mobile native clients open
**More actions** and **Open standalone preview**. Verify the file title and
content. Check disabled **Reveal in Finder** and its reason on every
unavailable surface. Use the actual host settings.

Save one PNG per step. Pair each with the specified Stitch PNG. Use the
base screenshot for Desktop Web. Compare tokens with the generated theme.
Keep the comparison tables in the PR and run the metrics on each revision
with its own Markdown tables, for example
`docs/dev/t128-metrics.sh HEAD .local/head-tables.md`. The M3 ranges refer
to the S1 sources. Update the ranges when those functions change.

Stop the fixture with Control-C. Remove the disposable Android emulators.
Verify the QA ports are free and no temporary simulator remains.
