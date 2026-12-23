import { pageTitle } from "./titles";

export default definePlugin({
  apiVersion: 2,
  name: "browserfeed",
  version: "1.0.0",
  sources: {
    config: {
      schema: {
        type: "object",
      },
      secrets: [],
    },
    poll: {
      intervalSeconds: 3600,
    },
  },
  handlers: {
    async poll({ cursor }) {
      await dex.log.info("Read browser feed page");

      const page = cursor === null ? 1 : cursor + 1;

      return {
        cursor: page,
        events: [
          {
            type: "feed.entry",
            changeKey: "preview-" + page,
            objects: [{ type: "entry", key: "preview" }],
            occurredAt: "2026-01-01T00:00:00Z",
            title: pageTitle(page),
          },
        ],
      };
    },
  },
});
