# Bot mascots

`BotAvatar` in `apps/web/src/components/bot-avatar.tsx` shows one of these
images for each Bot. The Bot ID selects the image.

Source: the IP as Logo library at <https://visualskills.dev/ip-as-logo>, made
with the [ip-as-logo skill](https://github.com/s1dashu/ip-as-logo-skill) (MIT).
The library states that each logo is free for commercial use.

Each file is the 512px library image, scaled to 128px WebP. To add a mascot,
add its file here and add its name to the list in `bot-avatar.tsx`. Any change
to the list, also an added name, gives most existing Bots a different mascot.
