// The app's build configuration, which mygo reads instead of mygo.json.
// Bun or Node 22.6+ evaluates this file, so `mygo build` and `mygo dev`
// need one of them on PATH; the CI workflows install Bun for that.
export default {
  name: "JumpBoard",
  identifier: "dev.lianxin.jumpboard",
  version: "1.3.0",
  copyright: "© 2026 lianxin",
  out: "build",
  urlSchemes: ["jumpboard"],
  updates: {
    publicKey: "0SNdmcXWzY4htKcDXdpKyI7Jt2sfEHGsPCrhyKM4bG0=",
    github: "lianxin255/jumpboard",
  },
  macos: {
    minimumSystemVersion: "13.0",
  },
};
