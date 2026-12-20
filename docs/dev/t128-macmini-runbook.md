# T-128 MacMini checks

Use a separate worktree and a disposable test account. Leave the primary
checkout, installed Dex app, production data, service and LaunchAgent alone.
Use Bash in each terminal at the same worktree root. Turn off shell tracing,
clipboard history, clipboard sharing and screen recording. Never print the
fixture token or keys. Keep sign-in screens, raw logs and result bundles
out of the report.

## Start the fixture once

In terminal A, run `mise run install web` and `mise run build apple`.
Check that XcodeGen, Caddy, jq and OpenSSL are on PATH. Use the default
ports. Stop if a QA port is busy. Leave the listener alone.

```sh
unset QA_HTTP_PORT QA_BACKEND_PORT QA_HTTPS_PORT QA_ALT_PORT QA_OPEN_PORT QA_NAV_PORT
mise exec -- bash apps/native/uitests/fixture.sh
```

Wait for `QA_READY`. Keep terminal A running through the last client.
In terminal B, paste the six values from the output at the prompts.
Keep this shell open. The URLs contain no credentials. Check the addresses
before you use the fixture authorization header.

```sh
set +x
umask 077
{
  read -r -p 'Fixture: ' fixture
  read -r -p 'Local: ' local_url
  read -r -p 'TLS primary: ' primary
  read -r -p 'TLS alternate: ' alternate
  read -r -p 'TLS no token: ' open
  read -r -p 'TLS navigation: ' navigation
}
[[ $fixture == */dex-apple-qa.* && -f "$fixture/auth-header" &&
   $local_url == http://127.0.0.1:19187 && $primary == https://127.0.0.1:19443 &&
   $alternate == https://127.0.0.1:19444 && $open == https://127.0.0.1:19445 &&
   $navigation == https://127.0.0.1:19446 ]] || exit 1
mkdir -p .local
out=$(mktemp -d "$PWD/.local/s1-qa.XXXXXXXX")
printf 'Results in %s\n' "$out"
backend=http://127.0.0.1:19188
```

One [fixture](../../apps/native/uitests/fixture.sh) starts two Dex processes.
Use **one authenticated workspace** for the manual comparison. `$primary`
and `$alternate` proxy `$backend` with TLS. They share `tls-home/data`.
`$navigation` adds the scripted link test. `$local_url` and `$open` use
the separate token-free `http-home/data` for smoke tests only.

## Create the shared data once

The fixture creates **Dex QA** (Bot `default`) with `faux/echo`. Keep that
default for the smoke tests. Give only the new child Session `faux/tool`.
The following commands create a Ready Task and publish Version 1 of
`report.html` through the Session. Run them in B. Stop on any error.

```sh
qa_api() {
  local route=$1
  shift
  curl -qfsS --noproxy '*' --max-time 10 --cacert "$fixture/ca.pem" \
    -H "@$fixture/auth-header" -H 'Content-Type: application/json' \
    "$primary/api/$route" "$@"
}
seed_review() {
  local workspace=$1 deadline
  task=$(qa_api tasks -d '{"title":"Review the release","assigneeBotId":"default","status":"ready"}' |
    jq -er 'select(.status=="ready") | .key') || return 1
  sid=$(qa_api bots/default/sessions -X POST | jq -er .id) || return 1
  qa_api "bots/default/sessions/$sid/settings" -X PUT \
    -d '{"provider":"faux","modelId":"tool"}' >/dev/null || return 1
  mkdir -p "$workspace" || return 1
  printf '%s\n' '<!doctype html><title>S1</title><h1>Review notes</h1>' > "$workspace/report.html" || return 1
  qa_api "bots/default/sessions/$sid/messages" -d "$(jq -cn --arg id "$(uuidgen)" \
    '{id:$id,text:"artifact_publish {\"path\":\"report.html\"}"}')" >/dev/null || return 1
  deadline=$((SECONDS + 30))
  until artifact=$(qa_api artifacts | jq -er --arg sid "$sid" \
    '.artifacts[] | select(.name=="report.html" and .version==1 and (.sessionId|tostring)==$sid) | .id'); do
    (( SECONDS < deadline )) || { echo 'No Version 1 after 30 seconds'; return 1; }
    sleep 1
  done
  printf 'Session %s, Task %s, Artifact %s\n' "$sid" "$task" "$artifact"
}
seed_review "$fixture/tls-home/data/agents/default/workspace"
```

Record the three IDs. Keep this workspace for each client below. The local
Finder check needs a separate data directory because only the embedded
Mac server can reveal files.

## Manual checks without XCTest

For each client follow the numbered steps below before you close it.
Use the same Bot, Session, Task and Artifact IDs. For sign-in on this
isolated Mac, use `pbcopy < "$fixture/token"`, paste into **Access token**,
select **Sign in**, then immediately run `pbcopy < /dev/null`. Decline
password storage. Do not copy the token to another host.

### Desktop Web and Mobile Web

In B run `printf '%s/b/default/s/%s\n' "$backend" "$sid"`. Open the URL in
a fresh private browser window. Sign in and open the Session. Use 1440 × 900,
then 390 × 844 with touch input. Keep the browser user agent. Both use the
same loopback backend as the TLS clients. For separate main and head images
use `mise run dev:screenshots -- .local/base` on main and
`mise run dev:screenshots -- .local/head .local/base` on the change.
Use Bash 4.4 or later. Bash 3.2 rejects the empty mode array.

### iPhone and iPad

Check `xcrun simctl list runtimes` and `xcrun simctl list devicetypes`.
The example uses the S1 runtime. Run this block once per form factor.
Change `surface` to `ipad` for the second run. Keep the UUID for cleanup.
Use the short status query again if needed. Stop after 60 seconds and mark
the run unverified if the device does not boot. Avoid `bootstatus -b`.

```sh
surface=iphone
app=$(find .local/apple-v1/build/dev -path '*ios_simulator/Dex.app' -print -quit)
bundle=$(/usr/libexec/PlistBuddy -c 'Print CFBundleIdentifier' "$app/Info.plist")
export QA_SIM_RUNTIME=com.apple.CoreSimulator.SimRuntime.iOS-26-3
type=com.apple.CoreSimulator.SimDeviceType.iPhone-17
if [[ $surface == ipad ]]; then type=com.apple.CoreSimulator.SimDeviceType.iPad-Pro-11-inch-M5-12GB; fi
device=$(xcrun simctl create "T128-$surface" "$type" "$QA_SIM_RUNTIME")
xcrun simctl boot "$device"
open -a Simulator --args -CurrentDeviceUDID "$device"
perl -e 'alarm 10; exec @ARGV' xcrun simctl list devices | grep -F "$device"
```

After the device shows **Booted** and the Home Screen appears, run these commands.

```sh
xcrun simctl keychain "$device" add-root-cert "$fixture/ca.pem"
xcrun simctl install "$device" "$app"
xcrun simctl launch "$device" "$bundle"
printf '%s\n' "$primary"
```

Enter the primary address in **Remote Server** and select **Connect**.
With Simulator pasteboard sync off, use
`xcrun simctl pbcopy "$device" < "$fixture/token"`. Paste in the secure
field, sign in and clear with `xcrun simctl pbcopy "$device" < /dev/null`.
After each step set `step` to its number and run
`xcrun simctl io "$device" screenshot "$out/s1-$surface-$step.png"`.
Use the iPad sidebar and Board breadcrumb when there is no phone Back button.
After the flow, clean up this device before you create the next one.

```sh
xcrun simctl shutdown "$device"
xcrun simctl delete "$device"
unset device
```

### macOS

Use an unlocked screen. If `lsof -nP -iTCP:8787 -sTCP:LISTEN` shows a
listener, skip the Mac launch. The app probes this port at startup.
Build a separate bundle in B. All manual Mac files stay under the fixture.

```sh
mac="$fixture/manual-mac"
mkdir -p "$mac/home"
id="io.recally.dex.qa.mac.$(uuidgen | tr '[:upper:]' '[:lower:]')"
(cd apps/native && unset NSGO_NOTARY_KEY && mise exec -- go tool nsgo build \
  -target macos_arm64 -id "$id" -channel none -installers=false -open=false \
  -sign=- -notarize= -output "$mac/build")
mac_app=$(find "$mac/build" -type d -name Dex.app -print -quit)
printf 'Manual Mac directory: %s\n' "$mac"
```

To prepare **local Finder** data, start a temporary seed server in terminal C.
Paste the printed manual Mac directory. Skip this step if port 19189 is busy.
This process owns only the new local data directory.

```sh
read -r -p 'Manual Mac directory: ' mac
env -i HOME="$mac/home" PATH=/usr/bin:/bin SHELL=/bin/sh DEX_FAKE_MODEL=1 \
  "$mac/../dex" serve --host 127.0.0.1 --port 19189 --data-dir "$mac/data" \
  >"$mac/seed.log" 2>&1
```

In B, after C starts listening, run this subshell. It leaves the original
IDs and authenticated API function intact.

```sh
(
  qa_api() {
    local route=$1
    shift
    curl -qfsS --noproxy '*' --max-time 10 -H 'Content-Type: application/json' \
      "http://127.0.0.1:19189/api/$route" "$@"
  }
  qa_api bots/default -X PUT \
    -d '{"name":"Dex QA","provider":"faux","modelId":"echo","thinkingLevel":"off"}' >/dev/null &&
    seed_review "$mac/data/agents/default/workspace"
)
```

Stop C with Control-C. Wait for it to exit before the app uses the directory.
In B, verify the port check again, then run the temporary executable directly.

```sh
env -i HOME="$mac/home" CFFIXED_USER_HOME="$mac/home" PATH=/usr/bin:/bin \
  DEX_DATA_DIR="$mac/data" "$mac_app/Contents/MacOS/Dex" >"$mac/app.log" 2>&1
```

Choose **Open Local Workspace**. On the local copy of `report.html` check
Finder as in step 6. Use **Dex > Switch Workspace** to connect to
`http://127.0.0.1:19188` for the shared remote flow. In C set `fixture=${mac%/manual-mac}` and
set `out` to the results directory printed by B. Use C for secure input
and screenshots while B runs the app. Forget the remote
workspace and quit the QA app before the smoke test. Check notifications
and the real OAuth callback only with dedicated test accounts.

### Android phone and tablet

Set `ANDROID_HOME` for platform 35 and build tools 35.0.0. Run
`mise run build android` in B. Use `emulator -list-avds` to select a
fresh disposable ARM64 Google APIs phone AVD. Repeat with a tablet AVD.
Use a writable test image that supports a system CA. In C run
`emulator -avd "$avd" -writable-system -no-snapshot` with the chosen name.
In B find the serial with `adb devices` and confirm the AVD name before
you install anything. Do not use a physical device.

```sh
read -r -p 'Disposable emulator serial: ' serial
adb -s "$serial" emu avd name
```

Install only the public `$fixture/ca.pem` as a system CA on that emulator.
For an already writable Android 13 Google APIs image use the following
commands. Stop if the image denies root or remount. Keep TLS checks enabled.

```sh
hash=$(openssl x509 -in "$fixture/ca.pem" -subject_hash_old -noout)
adb -s "$serial" root
adb -s "$serial" wait-for-device
adb -s "$serial" remount
adb -s "$serial" shell test ! -e "/system/etc/security/cacerts/$hash.0" &&
  adb -s "$serial" push "$fixture/ca.pem" "/system/etc/security/cacerts/$hash.0" &&
  adb -s "$serial" shell chmod 644 "/system/etc/security/cacerts/$hash.0"
adb -s "$serial" reboot
```

Wait for the Home Screen, then run these commands in B.

```sh
adb -s "$serial" install .local/android/Dex-android_arm64.apk
for url in "$primary" "$alternate"; do
  port=${url##*:}
  adb -s "$serial" reverse "tcp:$port" "tcp:$port"
done
adb -s "$serial" shell am start -n io.recally.dex/dev.oneo.nsgo.NsgoActivity
```

Connect to `$primary`. Focus **Access token** and use
`adb -s "$serial" shell -T 'read -r value; input text "$value"' < "$fixture/token"`.
Sign in. Set `surface` to `android-phone` or `android-tablet`. For each
step use `adb -s "$serial" exec-out screencap -p > "$out/s1-$surface-$step.png"`.
Run the Android smoke below after the manual checks on each emulator.

## Record each client

Use `desktop-web`, `mobile-web`, `macos`, `iphone`, `ipad`, `android-phone`
or `android-tablet` as the surface. Save only cropped QA windows or device
screens under `$out`. Name each PNG `s1-<surface>-<step>.png`. On macOS,
use `screencapture -i "$out/s1-macos-6.png"` and select only the QA region.

1. Open **Dex QA**, then **All sessions** and the recorded child Session.
2. Open **Board**.
3. Open **Review the release**. Record its key and the route or overlay.
4. Press Back. Check whether the overlay closes on Board. A Task route
   returning to Board does not verify overlay dismissal.
5. Press Back again. Record the parent route or the missing control at a root
   in `before=… back1=… back2=…` form.
6. In **Artifacts**, select `report.html`, Version 1. Check **Review notes**.
   On mobile native use **More actions > Open standalone preview**, verify
   the filename and text, then close the viewer. On local Mac use **More
   actions > Reveal in Finder** and verify the selected Version. Browsers
   have no native action.
7. On Web, mobile and remote Mac open **More actions**. Capture the disabled
   **Reveal in Finder** and **Requires a local workspace in the Mac app.**
   A hidden item or silent click fails. Do not force capabilities.

Create `s1-<surface>-stitch.png` with the [reference](t128-shell-refactor-plan.md#60-macmini-real-ui-verification-every-slice)
on the left and the capture on the right. Use main for Desktop Web. Record
navigation, entries, hierarchy, states, spacing and token colors per surface
in `$out/tables.md`. Mark blocked steps `unverified` with the reason.
Run `docs/dev/t128-metrics.sh HEAD "$out/tables.md"`. M3 ranges track
the S1 functions. Update them when those functions move.

## Independent smoke tests and cleanup

Run the [stock checks](../../apps/native/uitests/README.md) in B with the
same fixture. Each Apple runner removes its own temporary directory on exit.
`run-ios.sh` deletes its simulator. `run-macos.sh` removes its temporary
HOME and proxy. Neither leaves a manual client. The Mac runner needs the
actual Caddy binary ahead of shims and a free port 8787.

```sh
mise exec -- bash apps/native/uitests/run-macos.sh "$local_url" "$out/mac-smoke"
```

Skip the stock iOS runner while its blocking `bootstatus -b` probe is
unreliable. Use the manual flow above instead. These are the argument
lists for a working environment. The iPad switch test assumes a phone
Back control.

```sh
mise exec -- bash apps/native/uitests/run-ios.sh "$app" "$fixture" "$primary" "$alternate" "$open" "$navigation" "$out/iphone-smoke"
QA_SIM_DEVICE_TYPE=com.apple.CoreSimulator.SimDeviceType.iPad-Pro-11-inch-M5-12GB QA_IOS_ONLY=switch \
  mise exec -- bash apps/native/uitests/run-ios.sh "$app" "$fixture" "$primary" "$alternate" "$open" "$navigation" "$out/ipad-smoke"
```

The Android smoke clears app data and removes both reverse mappings.
For each disposable emulator, run the smoke then stop the emulator. If you
skip the smoke, remove the mappings with `adb -s "$serial" reverse --remove
tcp:19443` and repeat for `tcp:19444`. Delete only the confirmed test AVD
after the emulator exits.

```sh
uv run --script apps/native/uitests/android-smoke.py "$serial" "$fixture" "$primary" "$alternate"
adb -s "$serial" emu kill
read -r -p 'Stopped test AVD name: ' avd
avdmanager delete avd -n "$avd"
```

Close private windows and all QA clients. Confirm that the manual seed
server and QA app have exited. Stop terminal A with Control-C last.
Its trap stops both servers and Caddy and deletes the temporary homes,
data and keys. Verify cleanup in B. Investigate remaining owners without
stopping unrelated processes.

```sh
test ! -e "$fixture"
xcrun simctl list devices | grep -E 'T128-|DexAppleQA' || true
for port in 19187 19188 19189 19443 19444 19445 19446; do
  lsof -nP -iTCP:"$port" -sTCP:LISTEN
done
```
