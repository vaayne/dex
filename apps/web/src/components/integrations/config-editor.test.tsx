import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import type { PluginConfig } from "../../api/generated/types.gen";
import { useConfigEditor } from "./config-editor";

function renderEditor(schema?: PluginConfig, initial?: PluginConfig) {
  function Example() {
    const { editor, config, valid } = useConfigEditor(schema, initial);

    return (
      <>
        {editor}
        <output data-valid={valid}>{JSON.stringify(config)}</output>
      </>
    );
  }

  return renderToStaticMarkup(<Example />);
}

const rss = {
  type: "object",
  additionalProperties: false,
  required: ["url"],
  properties: {
    url: {
      type: "string",
      pattern: "^https://",
      description: "The absolute HTTPS URL of the RSS or Atom feed.",
    },
  },
};

test("shows the RSS URL field and blocks missing or non-HTTPS values", () => {
  const empty = renderEditor(rss);
  expect(empty).toContain("URL");
  expect(empty).toContain("The absolute HTTPS URL");
  expect(empty).toContain("Required");
  expect(empty).toContain('data-valid="false"');
  expect(renderEditor(rss, { url: "http://example.org" })).toContain("Must match");
  expect(renderEditor(rss, { url: "https://example.org" })).toContain('data-valid="true"');
});

test("applies defaults to new configurations and preserves existing values and unknown keys", () => {
  const schema = {
    type: "object",
    properties: {
      feed_mode: { type: "string", enum: ["brief", "full"], default: "brief", title: "Feed mode" },
      polling: {
        type: "object",
        properties: {
          enabled: { type: "boolean", default: true },
          retries: { type: "integer", minimum: 0, maximum: 5, default: 2 },
          tags: { type: "array", items: { type: "string" }, default: ["news"] },
        },
      },
    },
  };

  const created = renderEditor(schema);
  expect(created).toContain("Feed mode");
  expect(created).toContain('role="switch"');
  expect(created).toContain(
    "{&quot;feed_mode&quot;:&quot;brief&quot;,&quot;polling&quot;:{&quot;enabled&quot;:true,&quot;retries&quot;:2,&quot;tags&quot;:[&quot;news&quot;]}}",
  );
  const edited = renderEditor(schema, { feed_mode: "full", polling: { enabled: false }, extra: null });
  expect(edited).toContain(
    "{&quot;feed_mode&quot;:&quot;full&quot;,&quot;polling&quot;:{&quot;enabled&quot;:false},&quot;extra&quot;:null}",
  );
});

test("validates the supported field constraints", () => {
  const schema = {
    type: "object",
    properties: {
      endpoint: { type: "string", format: "uri" },
      name: { type: "string", maxLength: 2 },
      mode: { type: "string", enum: ["full"] },
      ratio: { type: "number", minimum: 0 },
      count: { type: "integer", maximum: 4 },
      labels: { type: "array", items: { type: "string", maxLength: 2 } },
    },
  };

  const html = renderEditor(schema, {
    endpoint: "relative",
    name: "long",
    mode: "short",
    ratio: -0.5,
    count: 4.5,
    labels: ["long"],
  });

  for (const error of [
    "Enter an absolute URI",
    "Use at most 2 characters",
    "Select an allowed value",
    "Use a value of at least 0",
    "Enter a whole number",
    "Item 1",
  ]) {
    expect(html).toContain(error);
  }

  expect(html).toContain('data-valid="false"');
  expect(renderEditor(schema, { count: 5 })).toContain("Use a value of at most 4");
});

test("uses JSON for complex schemas or incompatible stored values", () => {
  const complex = renderEditor({ oneOf: [rss] }, { url: "https://example.org" });
  expect(complex).toContain("<textarea");
  expect(complex).toContain('data-valid="true"');
  const incompatible = renderEditor(rss, { url: ["https://example.org"] });
  expect(incompatible).toContain("<textarea");
  expect(incompatible).toContain("URL: Enter a string");
  expect(incompatible).toContain('data-valid="false"');
});

test("omits configuration controls for an empty Webhook configuration", () => {
  const html = renderEditor({ type: "object", additionalProperties: false });
  expect(html).toBe('<output data-valid="true">{}</output>');
});

test("keeps repository configuration in Form mode with optional unique PR numbers", () => {
  const schema = {
    type: "object",
    required: ["repository"],
    properties: {
      repository: { type: "string" },
      pulls: { type: "array", items: { type: "integer", minimum: 1 }, maxItems: 2, uniqueItems: true },
    },
  };

  const render = (pulls: number[]) => renderEditor(schema, { repository: "vaayne/dex", pulls });
  expect(render([42, 43])).toContain('value="42, 43"');
  expect(render([42, 43])).toContain('data-valid="true"');

  for (const invalid of [[0], [1.5], [1, 1], [1, 2, 3]])
    expect(render(invalid)).toContain('data-valid="false"');
});
