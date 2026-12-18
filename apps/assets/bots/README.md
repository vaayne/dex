# Bot mascots

`BotAvatar` in `apps/web/src/components/bot-avatar.tsx` shows one of these
images when a Bot uses the default avatar (the Bot ID selects it) or picks one
in Bot settings (`avatar` is `mascot:<name>` there). A Bot can instead upload
its own image (`avatar` is `upload`); the file is stored with the Bot and
served by `PUT/GET /api/bots/{botId}/avatar-image`.

Source: the IP as Logo library at <https://visualskills.dev/ip-as-logo>, made
with the [ip-as-logo skill](https://github.com/s1dashu/ip-as-logo-skill) (MIT).
The library states that each logo is free for commercial use.

Each file is the 512px library image, scaled to 128px WebP. To add a mascot,
add its file here and add its name to the lists in `bot-avatar.tsx`,
`apps/web/embed.go`, and `internal/bot/avatar.go`. Any change to the lists,
also an added name, gives most existing Bots without a chosen avatar a
different mascot.
