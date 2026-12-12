package artifact

// PreviewResourceCSP permits self-contained inline HTML, CSS, and JavaScript.
// It is also used in a meta element for sandboxed srcdoc frames. It restricts
// document resources, not all browser networking (for example, WebRTC UDP).
const PreviewResourceCSP = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; connect-src 'none'; form-action 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'"

// PreviewCSP isolates raw Artifact responses. The embedding layer must also
// prevent self-navigation; the resource directives do not control it.
const PreviewCSP = "sandbox allow-scripts; " + PreviewResourceCSP
