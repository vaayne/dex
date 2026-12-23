package pluginhost

// PiG freezes each global namespace and accepts at most one dot in a name.
// Build the nested SDK in the execution VM only. The host checks all arguments.
const pluginSDK = `
const pluginLog = (message) => dexHost.log({level:"info", message:message.message});
for (const level of ["info","warn","error"]) {
 pluginLog[level] = (message, fields) => dexHost.log({level, message, fields});
}
globalThis.dex = {
 ...dexHost,
 log: pluginLog,
 artifacts: { publish: args => dexHost.publishArtifact(args) },
 fs: {
  readText: path => dexHost.data({op:"readText", path}),
  readBytes: path => dexHost.data({op:"readBytes", path}),
  writeText: (path, text) => dexHost.data({op:"writeText", path, text}),
  writeBytes: (path, bytes) => dexHost.data({op:"writeBytes", path, bytes}),
  list: (path = ".") => dexHost.data({op:"list", path}),
  stat: path => dexHost.data({op:"stat", path}),
  mkdir: path => dexHost.data({op:"mkdir", path}),
  remove: (path, {recursive = false} = {}) => dexHost.data({op:"remove", path, recursive})
 },
 kv: {
  get: key => dexHost.data({op:"get", key}),
  set: (key, value, {ttlSeconds = 0} = {}) => dexHost.data({op:"set", key, value, ttlSeconds}),
  list: (prefix = "") => dexHost.data({op:"keys", key:prefix}),
  delete: key => dexHost.data({op:"delete", key})
 },
 crypto: {
  hash: (algo, data) => dexHost.hash({algo, data}),
  hmac: (algo, key, data) => dexHost.hmac(typeof key === "string"
    ? {algo, key, data} : {algo, credential: key?.credential, data}),
  randomUUID: () => dexHost.randomUUID({}),
  randomBytes: n => dexHost.randomBytes({n})
 }
};
`
