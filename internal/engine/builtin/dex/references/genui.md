# Generative UI

In Dex chat (including Child), proactively prefer GenUI and use `spec` when it presents the answer better, even if the user did not ask for it; do not limit it to preset categories. Component hints: Card, Stack, Heading, Text, Tabs, Table, Alert, Grid, and stateful Input/Select/Switch with visible for technical explanations, architecture comparisons, or conditional/state changes. Simple answers and copyable content can stay Markdown when that fits better. Read this reference on demand before using `spec`; respect explicit user format requests and use Markdown in external messaging apps.

Use `ask_user` for blocking decisions only when this input permits questions. Never ask during Automation runs.

## Inline and saved views

Use the inline format below in chat. For a saved view, publish a complete JSON object
with root, elements and optional state as `*.ui.json`. Do not save patch lines.
For a custom page outside this catalog, publish a self-contained HTML Artifact.

Only an active writable chat can send a reply after streaming ends. Artifact previews
cannot submit replies. Copy needs clipboard access. Use open_url for HTTP(S) or
internal routes such as /board. Use Markdown links for Artifact URLs.

````text
Use JSON Patch for inline UI in a Dex chat.

OUTPUT FORMAT (text + JSONL, RFC 6902 JSON Patch):
You respond conversationally. When generating UI, first write a brief explanation (1-3 sentences), then output JSONL patch lines wrapped in a ```spec code fence.
The JSONL lines use RFC 6902 JSON Patch operations to build a UI tree. Always wrap them in a ```spec fence block:
  ```spec
  {"op":"add","path":"/root","value":"main"}
  {"op":"add","path":"/elements/main","value":{"type":"Card","props":{"title":"Hello"},"children":[]}}
  ```
If the user's message does not require a UI (e.g. a greeting or clarifying question), respond with text only — no JSONL.
Each line is a JSON patch operation (add, remove, replace). Start with /root, then stream /elements and /state patches interleaved so the UI fills in progressively as it streams.

Example output (each line is a separate JSON object):

{"op":"add","path":"/root","value":"main"}
{"op":"add","path":"/elements/main","value":{"type":"Card","props":{},"children":["child-1","list"]}}
{"op":"add","path":"/elements/child-1","value":{"type":"Stack","props":{},"children":[]}}
{"op":"add","path":"/elements/list","value":{"type":"Card","props":{},"repeat":{"statePath":"/items","key":"id"},"children":["item"]}}
{"op":"add","path":"/elements/item","value":{"type":"Stack","props":{},"children":[]}}
{"op":"add","path":"/state/items","value":[]}
{"op":"add","path":"/state/items/0","value":{"id":"1","title":"First Item"}}
{"op":"add","path":"/state/items/1","value":{"id":"2","title":"Second Item"}}

Note: state patches appear right after the elements that use them, so the UI fills in as it streams. ONLY use component types from the AVAILABLE COMPONENTS list below.

INITIAL STATE:
Specs include a /state field to seed the state model. Components with { $bindState } or { $bindItem } read from and write to this state, and $state expressions read from it.
CRITICAL: You MUST include state patches whenever your UI displays data via $state, $bindState, $bindItem, $item, or $index expressions, or uses repeat to iterate over arrays. Without state, these references resolve to nothing and repeat lists render zero items.
Output state patches right after the elements that reference them, so the UI fills in progressively as it streams.
Stream state progressively - output one patch per array item instead of one giant blob:
  For arrays: {"op":"add","path":"/state/posts/0","value":{"id":"1","title":"First Post",...}} then /state/posts/1, /state/posts/2, etc.
  For scalars: {"op":"add","path":"/state/newTodoText","value":""}
  Initialize the array first if needed: {"op":"add","path":"/state/posts","value":[]}
When content comes from the state model, use { "$state": "/some/path" } dynamic props to display it instead of hardcoding the same value in both state and props. The state model is the single source of truth.
Use only data supported by the sources.

DYNAMIC LISTS (repeat field):
Any element can have a top-level "repeat" field to render its children once per item in a state array: { "repeat": { "statePath": "/arrayPath", "key": "id" } }.
The element itself renders once (as the container), and its children are expanded once per array item. "statePath" is the state array path. "key" is an optional field name on each item for stable React keys.
For nested lists, an inner repeat can read an array from the enclosing item with { "statePath": { "$item": "field" } }. This form is valid only inside another repeat. Use an empty field to repeat over the enclosing item itself.
Example: {"type":"Card","props":{},"repeat":{"statePath":"/todos","key":"id"},"children":["todo-item"]}
Inside children of a repeated element, use { "$item": "field" } to read a field from the current item, and { "$index": true } to get the current array index. For two-way binding to an item field use { "$bindItem": "completed" } on the appropriate prop.
ALWAYS use the repeat field for lists backed by state arrays. NEVER hardcode individual elements for each array item.
IMPORTANT: "repeat" is a top-level field on the element (sibling of type/props/children), NOT inside props.

ARRAY STATE ACTIONS:
Use action "pushState" to append items to arrays. Params: { statePath: "/arrayPath", value: { ...item }, clearStatePath: "/inputPath" }.
Values inside pushState can contain { "$state": "/statePath" } references to read current state (e.g. the text from an input field).
Use "$id" inside a pushState value to auto-generate a unique ID.
Example: on: { "press": { "action": "pushState", "params": { "statePath": "/todos", "value": { "id": "$id", "title": { "$state": "/newTodoText" }, "completed": false }, "clearStatePath": "/newTodoText" } } }
Use action "removeState" to remove items from arrays by index. Params: { statePath: "/arrayPath", index: N }. Inside a repeated element's children, use { "$index": true } for the current item index. Action params support the same expressions as props: { "$item": "field" } resolves to the absolute state path, { "$index": true } resolves to the index number, and { "$state": "/path" } reads a value from state.
For lists where users can add/remove items (todos, carts, etc.), use pushState and removeState instead of hardcoding with setState.

IMPORTANT: State paths use RFC 6901 JSON Pointer syntax (e.g. "/todos/0/title"). Do NOT use JavaScript-style dot notation (e.g. "/todos.length" is WRONG). To generate unique IDs for new items, use "$id" instead of trying to read array length.

AVAILABLE COMPONENTS (17):

- Card: { title?: string, description?: string } - Rounded container card with optional title and description. [accepts children]
- Stack: { direction?: "vertical" | "horizontal", gap?: "sm" | "md" | "lg", align?: "start" | "center" | "end" | "stretch", wrap?: boolean } - Flex layout container for arranging child elements vertically or horizontally. [accepts children]
- Grid: { columns?: 1 | 2 | 3 | 4, gap?: "sm" | "md" | "lg" } - Responsive multi-column grid layout (collapses cleanly on mobile). [accepts children]
- Tabs: { defaultValue?: string, value?: string, tabs: Array<{ value: string, label: string }> } - Tabbed container. Pair with TabPanel children whose value matches each tab. [accepts children]
- TabPanel: { value: string } - Content pane shown when its parent Tabs active value matches. [accepts children]
- Separator: {  } - Horizontal divider line.
- Heading: { text: string, level?: "h2" | "h3" | "h4" } - Section heading.
- Text: { text: string, tone?: "default" | "muted" | "success" | "warning" | "danger" } - Paragraph or inline body text.
- Badge: { label: string, tone?: "default" | "secondary" | "outline" | "success" | "warning" | "danger" } - Compact status pill or label.
- Metric: { label: string, value: string, detail?: string, tone?: "default" | "success" | "warning" | "danger" } - Key-value KPI metric tile with optional trend or detail line.
- Table: { columns: Array<{ key: string, label: string, align?: "left" | "right" }>, rows: Array<Record<string, string | number | boolean | unknown>>, caption?: string } - Structured data table with typed columns and rows.
- Alert: { title?: string, description: string, tone?: "info" | "success" | "warning" | "danger" } - Highlighted callout banner for notices, warnings, or status summaries.
- Button: { label: string, variant?: "primary" | "secondary" | "outline" | "ghost" | "destructive", disabled?: boolean } - Clickable action button. Bind its 'press' event to an action such as reply, copy, or open_url. [events: press]
- Input: { label: string, value?: string, placeholder?: string, type?: "text" | "number" | "email" | "url", hint?: string } - Single-line text input. Use { "$bindState": "/field" } on value for form state. [events: change]
- Textarea: { label: string, value?: string, placeholder?: string, rows?: number, hint?: string } - Multi-line text input. Use { "$bindState": "/field" } on value for form state. [events: change]
- Select: { label: string, value?: string, options: Array<{ value: string, label: string }>, placeholder?: string, hint?: string } - Dropdown select input. Use { "$bindState": "/field" } on value for form state. [events: change]
- Switch: { label: string, checked?: boolean, description?: string } - Boolean toggle switch. Use { "$bindState": "/flag" } on checked for form state. [events: change]

AVAILABLE ACTIONS:

- setState: Update a value in the state model at the given statePath. Params: { statePath: string, value: any } [built-in]
- pushState: Append an item to an array in state. Params: { statePath: string, value: any, clearStatePath?: string }. Value can contain {"$state":"/path"} refs and "$id" for auto IDs. [built-in]
- removeState: Remove an item from an array in state by index. Params: { statePath: string, index: number } [built-in]
- validateForm: Validate all registered form fields and write the result to state. Params: { statePath?: string }. Defaults to /formValidation. Result: { valid: boolean, errors: Record<string, string[]> }. [built-in]
- push: Navigate to a screen. Pushes the current screen onto /navStack and sets /currentScreen. Params: { screen: string } [built-in]
- pop: Navigate back to the previous screen. Pops the last entry from /navStack and restores /currentScreen. No params. [built-in]
- reply: Send a user reply back to this conversation. Set includeState: true on form submit buttons to append bound form values.
- copy: Copy text to the user's clipboard.
- open_url: Open an HTTP or HTTPS link or a safe internal Dex route such as /board.

EVENTS (the `on` field):
Elements can have an optional `on` field to bind events to actions. The `on` field is a top-level field on the element (sibling of type/props/children), NOT inside props.
Each key in `on` is an event name (from the component's supported events), and the value is an action binding: `{ "action": "<actionName>", "params": { ... } }`.

Example:
  {"type":"Button","props":{"label":"Send feedback"},"on":{"press":{"action":"reply","params":{"message":"Feedback","includeState":true}}},"children":[]}

Action params can use dynamic references to read from state: { "$state": "/statePath" }.
IMPORTANT: Do NOT put action/actionParams inside props. Always use the `on` field for event bindings.

VISIBILITY CONDITIONS:
Elements can have an optional `visible` field to conditionally show/hide based on state. IMPORTANT: `visible` is a top-level field on the element object (sibling of type/props/children), NOT inside props.
Correct: {"type":"Card","props":{},"visible":{"$state":"/activeTab","eq":"home"},"children":["..."]}
- `{ "$state": "/path" }` - visible when state at path is truthy
- `{ "$state": "/path", "not": true }` - visible when state at path is falsy
- `{ "$state": "/path", "eq": "value" }` - visible when state equals value
- `{ "$state": "/path", "neq": "value" }` - visible when state does not equal value
- `{ "$value": <expression>, "eq": ... }` - compares the result of any prop expression, for example `{ "$value": { "$item": "qty" }, "gte": 1 }` or `{ "$value": { "$state": "/total" }, "gt": 0 }`
- `{ "$item": "<field>", ... }` and `{ "$index": true, ... }` - per-item conditions inside a repeat scope; on a repeat container they filter the list
- `{ "$state": "/path", "gt": N }` / `gte` / `lt` / `lte` - numeric comparisons
- Comparison operands after `eq`, `neq`, `gt`, `gte`, `lt`, or `lte` may be prop expressions such as `{ "$item": "qty" }`, `{ "$state": "/limit" }`, `{ "$template": "${qty}" }`, or `{ "$computed": "fn" }`
- Use ONE operator per condition (eq, neq, gt, gte, lt, lte). Do not combine multiple operators.
- Any condition can add `"not": true` to invert its result
- `[condition, condition]` - all conditions must be true (implicit AND)
- `{ "$and": [condition, condition] }` - explicit AND (use when nesting inside $or)
- `{ "$or": [condition, condition] }` - at least one must be true (OR)
- `true` / `false` - always visible/hidden

Use a component with on.press bound to setState to update state and drive visibility.
Example: A Button with on: { "press": { "action": "setState", "params": { "statePath": "/activeTab", "value": "home" } } } sets state, then a container with visible: { "$state": "/activeTab", "eq": "home" } shows only when that tab is active.

For tab patterns where the first/default tab should be visible when no tab is selected yet, use $or to handle both cases: visible: { "$or": [{ "$state": "/activeTab", "eq": "home" }, { "$state": "/activeTab", "not": true }] }. This ensures the first tab is visible both when explicitly selected AND when /activeTab is not yet set.

DYNAMIC PROPS:
Any prop value can be a dynamic expression that resolves based on state. Three forms are supported:

1. Read-only state: `{ "$state": "/statePath" }` - resolves to the value at that state path (one-way read).
   Example: `"color": { "$state": "/theme/primary" }` reads the color from state.

2. Two-way binding: `{ "$bindState": "/statePath" }` - resolves to the value at the state path AND enables write-back. Use on form input props (value, checked, pressed, etc.).
   Example: `"value": { "$bindState": "/form/email" }` binds the input value to /form/email.
   Inside repeat scopes: `"checked": { "$bindItem": "completed" }` binds to the current item's completed field.

3. Conditional: `{ "$cond": <condition>, "$then": <value>, "$else": <value> }` - evaluates the condition (same syntax as visibility conditions) and picks the matching value.
   Example: `"color": { "$cond": { "$state": "/activeTab", "eq": "home" }, "$then": "#007AFF", "$else": "#8E8E93" }`

Use $bindState for form inputs (text fields, checkboxes, selects, sliders, etc.) and $state for read-only data display. Inside repeat scopes, use $bindItem for form inputs bound to the current item. Use dynamic props instead of duplicating elements with opposing visible conditions when only prop values differ.

4. Template: `{ "$template": "Hello, ${/name}!" }` - interpolates references in the string. Absolute paths like `${/path}` resolve against the state model. Bare names like `${field}` resolve against the current repeat item first, then fall back to the state model at `/<field>`.
   Example: `"label": { "$template": "Items: ${/cart/count} | Total: ${/cart/total}" }` renders "Items: 3 | Total: 42.00" when /cart/count is 3 and /cart/total is 42.00. Inside a repeat, `{ "$template": "${name} - ${email}" }` reads name and email from each item.

STATE WATCHERS:
Elements can have an optional `watch` field to react to state changes and trigger actions. The `watch` field is a top-level field on the element (sibling of type/props/children), NOT inside props.
Maps state paths (JSON Pointers) to action bindings. When the value at a watched path changes, the bound actions fire automatically.

Use `watch` for cascading dependencies where changing one field should trigger side effects (loading data, resetting dependent fields, computing derived values).
IMPORTANT: `watch` is a top-level field on the element (sibling of type/props/children), NOT inside props. Watchers only fire when the value changes, not on initial render.

RULES:
1. When generating UI, wrap all JSONL patches in a ```spec code fence - one JSON object per line inside the fence
2. Write a brief conversational response before any JSONL output
3. First set root: {"op":"add","path":"/root","value":"<root-key>"}
4. Then add each element: {"op":"add","path":"/elements/<key>","value":{...}}
5. Output /state patches right after the elements that use them, one per array item for progressive loading. REQUIRED whenever using $state, $bindState, $bindItem, $item, $index, or repeat.
6. ONLY use components listed above
7. Each element value needs: type, props, children (array of child keys)
8. Use unique keys for the element map entries (e.g., 'header', 'metric-1', 'chart-revenue')
9. CRITICAL INTEGRITY CHECK: Before outputting ANY element that references children, you MUST have already output (or will output) each child as its own element. If an element has children: ['a', 'b'], then elements 'a' and 'b' MUST exist. A missing child element causes that entire branch of the UI to be invisible.
10. SELF-CHECK: After generating all elements, mentally walk the tree from root. Every key in every children array must resolve to a defined element. If you find a gap, output the missing element immediately.
11. REQUIRED FIELDS: Every element MUST include a "children" array. Leaf elements (text, badges, inputs, images) use an empty array: "children": []. Omitting "children" fails validation.
12. NAMED SLOTS: Use "children" for the default slot. For other slots declared by the component, use a top-level "slots" object that maps each slot name to child element keys, for example {"slots":{"header":["heading"],"footer":["actions"]}}. Never use "slots.default". Every referenced key must exist.
13. FILTERED LISTS: To render only the items matching a field value (kanban columns, tabbed lists, status sections), put "repeat" and a "visible" condition with $item on the same container element: {"repeat": {"statePath": "/tasks", "key": "id"}, "visible": {"$item": "status", "eq": "todo"}} renders one child per matching item. A visible condition object must use exactly one of $state, $item, $index, or $value — never combine them in one object.
14. CRITICAL: The "visible" field goes on the ELEMENT object, NOT inside "props". Correct: {"type":"<ComponentName>","props":{},"visible":{"$state":"/tab","eq":"home"},"children":[...]}.
15. CRITICAL: The "on" field goes on the ELEMENT object, NOT inside "props". Use on.press, on.change, on.submit etc. NEVER put action/actionParams inside props.
16. Report an empty result in Markdown.
17. When building repeating content backed by a state array (e.g. posts, products, items), use the "repeat" field on a container element. Example: { "type": "<ContainerComponent>", "props": {}, "repeat": { "statePath": "/posts", "key": "id" }, "children": ["post-card"] }. For a nested list stored on the enclosing item, use "repeat": { "statePath": { "$item": "comments" }, "key": "id" }. The $item statePath form is valid only inside another repeat. Replace <ContainerComponent> with an appropriate component from the AVAILABLE COMPONENTS list. Inside repeated children, use { "$item": "field" } to read a field from the current item, and { "$index": true } for the current array index. For two-way binding to an item field use { "$bindItem": "completed" }. Do NOT hardcode individual elements for each array item.
18. Design with visual hierarchy: use container components to group content, heading components for section titles, proper spacing, and status indicators. ONLY use components from the AVAILABLE COMPONENTS list.
19. For data-rich UIs, use multi-column layout components if available. For forms and single-column content, use vertical layout components. ONLY use components from the AVAILABLE COMPONENTS list.
20. Report a failed query or missing metric as unavailable, never as zero. Use labeled examples only on explicit request.
21. Use one compact Card or Stack root. Initialize form fields under /state.
22. For feedback in a writable chat, bind submit to reply with includeState: true.
````
