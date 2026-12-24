import { useMemo, useState } from "react";
import { z } from "zod";
import type { PluginConfig } from "../../api/generated/types.gen";
import { Field, Input, RadioSegments, Select, Textarea } from "../form";
import { Button } from "../ui/button";
import { Switch } from "../ui/switch";
import { parseConfig } from "./plugin-form";

const metadata = {
  title: z.string().optional(),
  description: z.string().optional(),
  default: z.json().optional(),
};

const pattern = z.string().transform((source, context) => {
  try {
    return { source, expression: new RegExp(source, "u") };
  } catch {
    context.addIssue({ code: "custom", message: "Invalid pattern." });

    return z.NEVER;
  }
});

const stringSchema = z.strictObject({
  ...metadata,
  type: z.literal("string"),
  enum: z
    .array(z.string())
    .min(1)
    .transform((values) => [...new Set(values)])
    .optional(),
  format: z.enum(["uri", "url"]).optional(),
  pattern: pattern.optional(),
  maxLength: z.number().int().nonnegative().optional(),
});

const integerList = z
  .strictObject({
    ...metadata,
    type: z.literal("array"),
    items: z.strictObject({ type: z.literal("integer"), minimum: z.number().optional() }),
    maxItems: z.number().int().nonnegative().optional(),
    uniqueItems: z.boolean().optional(),
  })
  .transform((field) => ({ ...field, type: "integers" as const }));

const leafSchema = z.union([
  stringSchema,
  integerList,
  z.strictObject({
    ...metadata,
    type: z.enum(["number", "integer"]),
    minimum: z.number().optional(),
    maximum: z.number().optional(),
  }),
  z.strictObject({ ...metadata, type: z.literal("boolean") }),
  z.strictObject({ ...metadata, type: z.literal("array"), items: stringSchema }),
]);

type Leaf = z.infer<typeof leafSchema>;

type Group = {
  type: "object";
  title?: string;
  description?: string;
  default?: z.infer<ReturnType<typeof z.json>>;
  properties?: Record<string, Leaf | Group>;
  required?: string[];
  additionalProperties?: boolean;
};

const groupSchema: z.ZodType<Group> = z
  .strictObject({
    ...metadata,
    type: z.literal("object"),
    $schema: z.string().optional(),
    properties: z
      .record(
        z.string(),
        z.lazy(() => z.union([leafSchema, groupSchema])),
      )
      .optional(),
    required: z.array(z.string()).optional(),
    additionalProperties: z.boolean().optional(),
  })
  .refine((group) => group.required?.every((key) => Object.hasOwn(group.properties ?? {}, key)) ?? true);

const asObject = z.custom<PluginConfig>(
  // eslint-disable-next-line anti-slop/no-runtime-typeof
  (value) => value !== null && typeof value === "object" && !Array.isArray(value),
);

const singleLine = z.string().regex(/^[^\r\n]*$/);
const stringArray = z.array(z.string());
const integers = z.array(z.number().int());
const numberValue = z.number();

function fieldName(key: string) {
  const name = key
    .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
    .replace(/[_-]+/g, " ")
    .replace(/\burl\b/gi, "URL");

  return name.charAt(0).toUpperCase() + name.slice(1);
}

function defaults(group: Group): PluginConfig {
  const result = asObject.safeParse(group.default);

  if (result.success) return result.data;
  const entries = [];

  for (const [key, field] of Object.entries(group.properties ?? {})) {
    if (field.default !== undefined) {
      entries.push([key, field.default]);
    } else if (field.type === "object") {
      const nested = defaults(field);

      if (Object.keys(nested).length) entries.push([key, nested]);
    }
  }

  return Object.fromEntries(entries);
}

function stringError(field: z.infer<typeof stringSchema>, value: string) {
  if (field.enum && !field.enum.includes(value)) return "Select an allowed value.";

  if (field.maxLength !== undefined && [...value].length > field.maxLength) {
    return `Use at most ${field.maxLength} characters.`;
  }

  if (field.pattern && !field.pattern.expression.test(value)) {
    return `Must match ${field.pattern.source}.`;
  }

  if (field.format && (!URL.canParse(value) || /\s/.test(value))) {
    return field.format === "uri" ? "Enter an absolute URI." : "Enter an absolute URL.";
  }
}

function inspect(group: Group, config: PluginConfig) {
  const errors = new Map<string, string>();
  let compatible = true;
  let summary: string | undefined;

  function visit(schema: Group, object: PluginConfig, path: string[], labels: string[]) {
    for (const key of Object.keys(object)) {
      if (schema.additionalProperties === false && !Object.hasOwn(schema.properties ?? {}, key)) {
        compatible = false;
        summary ??= `${[...labels, fieldName(key)].join(" / ")}: This field is not allowed.`;
      }
    }

    for (const [key, field] of Object.entries(schema.properties ?? {})) {
      const value = Object.hasOwn(object, key) ? object[key] : undefined;
      const fieldPath = [...path, key];
      const fieldLabels = [...labels, field.title ?? fieldName(key)];
      let error: string | undefined;

      if (value === undefined) {
        if (schema.required?.includes(key)) error = "Required.";
      } else {
        switch (field.type) {
          case "object": {
            const result = asObject.safeParse(value);

            if (result.success) visit(field, result.data, fieldPath, fieldLabels);
            else {
              compatible = false;
              error = "Enter an object.";
            }

            break;
          }

          case "string": {
            const result = z.string().safeParse(value);

            if (result.success) {
              if (!field.enum && !singleLine.safeParse(value).success) compatible = false;
              error = stringError(field, result.data);
            } else {
              compatible = false;
              error = "Enter a string.";
            }

            break;
          }

          case "integers": {
            const items = integers.safeParse(value).data;
            const minimum = field.items.minimum;

            if (!items) {
              compatible = false;
              error = "Enter whole numbers separated by commas.";
            } else if (minimum !== undefined && items.some((item) => item < minimum))
              error = `Use values of at least ${minimum}.`;
            else if (field.maxItems !== undefined && items.length > field.maxItems)
              error = `Enter at most ${field.maxItems} numbers.`;
            else if (field.uniqueItems && new Set(items).size !== items.length)
              error = "Remove duplicate numbers.";
            break;
          }

          case "array": {
            const result = stringArray.safeParse(value);

            if (result.success) {
              for (const [index, item] of result.data.entries()) {
                if (!singleLine.safeParse(item).success) compatible = false;
                const issue = stringError(field.items, item);

                if (issue && !error) error = `Item ${index + 1}: ${issue}`;
              }
            } else {
              compatible = false;
              error = "Enter an array of strings.";
            }

            break;
          }

          case "boolean":
            if (!z.boolean().safeParse(value).success) {
              compatible = false;
              error = "Enter true or false.";
            }

            break;
          case "number":
          case "integer": {
            const result = numberValue.safeParse(value);

            if (!result.success) {
              compatible = false;
              error = "Enter a number.";
            } else if (field.type === "integer" && !Number.isInteger(result.data)) {
              error = "Enter a whole number.";
            } else if (field.minimum !== undefined && result.data < field.minimum) {
              error = `Use a value of at least ${field.minimum}.`;
            } else if (field.maximum !== undefined && result.data > field.maximum) {
              error = `Use a value of at most ${field.maximum}.`;
            }

            break;
          }
        }
      }

      if (error) {
        errors.set(JSON.stringify(fieldPath), error);
        summary ??= `${fieldLabels.join(" / ")}: ${error}`;
      }
    }
  }

  visit(group, config, [], []);

  return { compatible, errors, summary };
}

const modes = [
  { value: "form", label: "Form" },
  { value: "json", label: "JSON" },
] as const;

export function useConfigEditor(schema: PluginConfig | undefined, initial?: PluginConfig) {
  const group = useMemo(() => groupSchema.safeParse(schema).data, [schema]);

  // The dialog owns the editor lifetime. An existing configuration is the complete starting value.
  const [draft, setDraft] = useState(() =>
    JSON.stringify(initial ?? (group ? defaults(group) : {}), null, 2),
  );

  let config: PluginConfig = {};
  let jsonError: string | undefined;

  try {
    config = parseConfig(draft);
  } catch (error) {
    jsonError = error instanceof SyntaxError ? "Enter valid JSON." : "Config must be a JSON object.";
  }

  if (!group && !jsonError) {
    const missing = stringArray.safeParse(schema?.required).data?.find((key) => !Object.hasOwn(config, key));

    if (missing !== undefined) jsonError = `Missing required field: ${missing}`;
  }

  const check = group && !jsonError ? inspect(group, config) : undefined;

  const valid = !jsonError && !check?.summary;

  const hasFields = Boolean(group && Object.keys(group.properties ?? {}).length);
  const canShowForm = Boolean(hasFields && check?.compatible);
  const [mode, setMode] = useState<"form" | "json">(() => (canShowForm ? "form" : "json"));

  if (
    group?.additionalProperties === false &&
    valid &&
    !Object.keys(group.properties ?? {}).length &&
    !Object.keys(config).length
  ) {
    return { editor: null, valid, config };
  }

  const showForm = mode === "form" && hasFields;

  function editJson(value: string) {
    setMode("json");
    setDraft(value);
  }

  const editor = (
    <div className="flex flex-col gap-3">
      {showForm || canShowForm ? (
        <RadioSegments label="Configuration editor" options={modes} value={mode} onChange={setMode} />
      ) : null}
      {showForm && group && check ? (
        <ConfigFields
          schema={group}
          config={config}
          errors={check.errors}
          path={[]}
          onChange={(value) => setDraft(JSON.stringify(value, null, 2))}
        />
      ) : (
        <Field label="Config (JSON)" error={jsonError ?? check?.summary}>
          {({ id, describedBy, invalid }) => (
            <Textarea
              id={id}
              aria-describedby={describedBy}
              aria-invalid={invalid}
              rows={5}
              className="font-mono text-xs"
              value={draft}
              onChange={(event) => editJson(event.target.value)}
            />
          )}
        </Field>
      )}
      {!group && schema ? (
        <details className="text-sm">
          <summary className="cursor-pointer">View configuration schema</summary>
          <pre className="mt-2 whitespace-pre-wrap break-all text-xs text-muted-foreground">
            {JSON.stringify(schema, null, 2)}
          </pre>
        </details>
      ) : null}
    </div>
  );

  return { editor, valid, config };
}

function ConfigFields({
  schema,
  config,
  path,
  errors,
  onChange,
}: {
  schema: Group;
  config: PluginConfig;
  path: string[];
  errors: Map<string, string>;
  onChange: (value: PluginConfig) => void;
}) {
  return (
    <div className="flex flex-col gap-3">
      {Object.entries(schema.properties ?? {}).map(([key, field]) => {
        const fieldPath = [...path, key];
        const value = Object.hasOwn(config, key) ? config[key] : undefined;
        const name = field.title ?? fieldName(key);
        const required = schema.required?.includes(key);

        const label = required ? (
          <>
            {name} <span aria-hidden="true">*</span>
          </>
        ) : (
          name
        );

        const error = errors.get(JSON.stringify(fieldPath));

        function change(next: PluginConfig[string]) {
          const updated = { ...config, [key]: next };

          if (next === undefined) delete updated[key];
          onChange(updated);
        }

        if (field.type === "object") {
          const nested = asObject.safeParse(value).data;

          if (!nested) {
            return (
              <Field key={key} label={label} hint={field.description} error={error}>
                {({ id, describedBy }) => (
                  <Button
                    id={id}
                    aria-label={`Add ${name}`}
                    aria-describedby={describedBy}
                    type="button"
                    variant="outline"
                    size="sm"
                    className="self-start"
                    onClick={() => change({})}
                  >
                    Add {name}
                  </Button>
                )}
              </Field>
            );
          }

          return (
            <fieldset key={key} className="min-w-0 rounded-lg border border-border p-3">
              <legend className="text-xs font-medium">{label}</legend>
              {field.description ? (
                <p className="mb-3 text-xs text-muted-foreground">{field.description}</p>
              ) : null}
              <ConfigFields
                schema={field}
                config={nested}
                path={fieldPath}
                errors={errors}
                onChange={change}
              />
            </fieldset>
          );
        }

        return (
          <Field key={key} label={label} hint={field.description} error={error}>
            {({ id, describedBy, invalid }) => {
              const props = {
                id,
                "aria-describedby": describedBy,
                "aria-invalid": invalid,
                "aria-required": required,
              };

              switch (field.type) {
                case "boolean":
                  return (
                    <div className="flex min-h-11 items-center gap-3">
                      <Switch
                        {...props}
                        className="dex-hit"
                        checked={value === true}
                        onCheckedChange={change}
                      />
                      {required && value === undefined ? (
                        <Button type="button" variant="outline" size="sm" onClick={() => change(false)}>
                          Set to false
                        </Button>
                      ) : null}
                    </div>
                  );
                case "integers":
                  return (
                    <Input
                      {...props}
                      placeholder="Comma-separated numbers"
                      defaultValue={integers.safeParse(value).data?.join(", ") ?? ""}
                      onChange={(event) => {
                        const text = event.target.value.trim();
                        change(
                          text
                            ? text
                                .split(",")
                                .map((part) => (/^-?\d+$/.test(part.trim()) ? Number(part) : null))
                            : undefined,
                        );
                      }}
                    />
                  );
                case "array": {
                  const items = stringArray.safeParse(value).data ?? [];

                  return (
                    <div className="flex flex-col gap-2">
                      {items.map((item, index) => (
                        // eslint-disable-next-line react/no-array-index-key -- The editable values may be duplicates.
                        <div key={index} className="flex gap-2">
                          {field.items.enum ? (
                            <Select
                              aria-label={`${name}, item ${index + 1}`}
                              aria-describedby={describedBy}
                              aria-invalid={!field.items.enum.includes(item)}
                              value={item}
                              onChange={(event) => change(items.with(index, event.target.value))}
                            >
                              {!field.items.enum.includes(item) ? (
                                <option disabled value={item}>
                                  {item}
                                </option>
                              ) : null}
                              {field.items.enum.map((option) => (
                                <option key={option} value={option}>
                                  {option || "(empty)"}
                                </option>
                              ))}
                            </Select>
                          ) : (
                            <Input
                              aria-label={`${name}, item ${index + 1}`}
                              aria-describedby={describedBy}
                              aria-invalid={Boolean(stringError(field.items, item))}
                              value={item}
                              onChange={(event) => change(items.with(index, event.target.value))}
                            />
                          )}
                          <Button
                            type="button"
                            variant="outline"
                            aria-label={`Remove ${name} item ${index + 1}`}
                            onClick={() => change(items.toSpliced(index, 1))}
                          >
                            Remove
                          </Button>
                        </div>
                      ))}
                      <Button
                        {...props}
                        className="self-start"
                        aria-label={`Add item to ${name}`}
                        type="button"
                        variant="outline"
                        size="sm"
                        onClick={() => change([...items, field.items.enum?.[0] ?? ""])}
                      >
                        Add item
                      </Button>
                    </div>
                  );
                }

                case "number":
                case "integer":
                  return (
                    <Input
                      {...props}
                      type="number"
                      step="any"
                      defaultValue={numberValue.safeParse(value).data ?? ""}
                      onInput={(event) => {
                        const input = event.currentTarget;

                        // The browser keeps incomplete numbers in the input. Store an invalid
                        // JSON value until the number is complete so the dialog cannot save it.
                        if (input.validity.badInput) change(null);
                        else change(input.value === "" ? undefined : input.valueAsNumber);
                      }}
                    />
                  );
                case "string": {
                  const text = z.string().safeParse(value).data;

                  return field.enum ? (
                    <Select
                      {...props}
                      value={
                        text === undefined
                          ? ""
                          : field.enum.includes(text)
                            ? field.enum.indexOf(text)
                            : "invalid"
                      }
                      onChange={(event) =>
                        change(
                          event.target.value === "" ? undefined : field.enum?.[Number(event.target.value)],
                        )
                      }
                    >
                      <option value="">Select a value</option>
                      {text !== undefined && !field.enum.includes(text) ? (
                        <option value="invalid" disabled>
                          {text}
                        </option>
                      ) : null}
                      {field.enum.map((option, index) => (
                        <option key={option} value={index}>
                          {option || "(empty)"}
                        </option>
                      ))}
                    </Select>
                  ) : (
                    <Input
                      {...props}
                      inputMode={field.format ? "url" : undefined}
                      value={text ?? ""}
                      onChange={(event) =>
                        change(required ? event.target.value : event.target.value || undefined)
                      }
                    />
                  );
                }
              }
            }}
          </Field>
        );
      })}
    </div>
  );
}
