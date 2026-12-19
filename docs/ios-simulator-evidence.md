# iOS Simulator evidence

Run date: 2026-12-19
Runner: MacBook (dex-agent)
Runtime: iOS 26.5, iPhone 17 simulator

The QA fixture reached `QA_READY` after the fixture Caddy shim fix in commit 67b5bab8. `mise run build apple` passed and `run-ios.sh` exported PNG screenshots into the MacBook Runner workspace at `.local/apple-v1/qa/ios`.

Exported screenshots include `01-first-launch`, `02-untrusted-tls`, `03-no-auth-rejected`, `04-sign-in`, `05-echo`, `06-background-catch-up`, `11-attachment-ready`, `12-attachment-sent`, and `15-attachment-picker`.

Passed UI tests include untrusted TLS, trusted sign-in and background catch-up, attachment picker and send, Dex input focus, and Safari input focus. The `switch` and `navigation` cases failed in the existing workspace-switch and external-navigation flows. Those failures do not invalidate the passed attachment and chat-input evidence. The exact logs remain in `.local/apple-v1/qa/ios` on the MacBook Runner.

Physical iPhone was detected as iPhone 16 Pro Max (UDID 00008140-001660392813C01C). Installation was attempted with the generated Apple app, but the artifact is an `ios_simulator` build. `xcrun devicectl device install app` rejected it with `ApplicationVerificationFailed`, `0xe8008014`, invalid code signature. A device-signed build and provisioning profile are required before hardware screenshots can run.

The `switch` failure is a missing `Back` control at AppleSmoke.swift:265. The `navigation` failure cannot find `Ordinary outside link` in embedded General settings at AppleSmoke.swift:363. Both failures are retained in `switch.log` and `navigation.log`.
