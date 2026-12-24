export default definePlugin({
  apiVersion: 2,
  name: "browsertools",
  version: "1.0.0",
  tools: {
    config: {
      schema: {
        type: "object",
      },
      secrets: ["token"],
    },
    definitions: [
      {
        name: "lookup",
        description: "Look up a fixture.",
        parameters: {
          type: "object",
        },
      },
      {
        name: "check",
        description: "Check a fixture.",
        parameters: {
          type: "object",
        },
      },
    ],
  },
  handlers: { tools: { lookup: () => ({ content: "lookup" }), check: () => ({ content: "check" }) } },
});
