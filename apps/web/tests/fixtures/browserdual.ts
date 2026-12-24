export default definePlugin({
  apiVersion: 2,
  name: "browserdual",
  version: "1.0.0",
  events: {
    config: { schema: { type: "object", additionalProperties: false }, secrets: [] },
    poll: { intervalSeconds: 3600 },
  },
  tools: {
    config: { schema: { type: "object" }, secrets: [] },
    definitions: [{ name: "lookup", description: "Look up a fixture.", parameters: { type: "object" } }],
  },
  handlers: {
    async poll() {
      return { events: [] };
    },
    tools: { lookup: () => ({ content: "lookup" }) },
  },
});
