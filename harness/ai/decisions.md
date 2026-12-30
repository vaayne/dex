# Native decisions

Use [ProviderConfig.Decide](decision_example_test.go) with an explicit model,
a versioned base URL and the instance API key. The example runs on a local
HTTP server. Its output shows the fixture values only.

| DirectoryID                                                       | BaseURL                                          | Example model     |
| ----------------------------------------------------------------- | ------------------------------------------------ | ----------------- |
| [typesafe](https://docs.typesafe.ai/api/system-one)               | https://api.typesafe.ai/v1                       | jev-latest        |
| [openai](https://developers.openai.com/api/docs/guides/decisions) | https://api.openai.com/v1                        | gpt-6-luna        |
| [google](https://aistudio.google.com/docs/decisions-api)          | https://generativelanguage.googleapis.com/v1beta | gemini-decision-2 |

The directory ID selects the protocol. If the instance lists models, the
requested ID must be on that list. For a dedicated model, pass its ID directly
without registering a chat provider. The native endpoint checks model support.
The call does not change chat registration or try another endpoint.

Use 1 to 1000 named questions (400 for OpenAI). Names accept 1 to 64 ASCII
letters, digits, underscores or hyphens. Supply text or inline PNG or JPEG
images. [Jev images](https://docs.typesafe.ai/images) are experimental.
The client sends the opt-in header only for requests with images.

- With instructions alone, read Probability as the probability of a true statement.
- Use 2 to 255 named Choices. Read Choice and the distribution by option name.
- Use 2 to 10 ordered Levels for [Jev](https://docs.typesafe.ai/primitives/score) and OpenAI.
  Google accepts 2 to 255 levels. Read the fractional Score
  and the distribution by zero-based index. OpenAI labels use the same decimal indices.

Set a context deadline. Check the call error first. A malformed response fails
the call. For OpenAI, check Refused on each answer before reading its values.
[Jev](https://api.typesafe.ai/openapi.json) requires confidence for choice and score
answers. The score legend must match every requested level. A binary answer
can omit confidence.

Use `errors.AsType[*ai.DecisionHTTPError](err)` to read StatusCode.
A Google safety block rejects the entire request with HTTP 400. SafetyCode
contains `safety`, `prohibited_content`, `blocklist`, `image_safety`, or
`content_blocked`. For other errors, malformed bodies or bodies over 64 KiB,
SafetyCode is empty. The caller owns thresholds and authorization.
