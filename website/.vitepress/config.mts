import { readFileSync } from "node:fs";
import { defineConfig } from "vitepress";

const repo = "https://github.com/rif223/tsbox";

// The version in the menu is the newest release in the changelog.
const changelog = readFileSync(new URL("../../CHANGELOG.md", import.meta.url), "utf8");
const version = changelog.match(/^## \[(\d+\.\d+\.\d+)\]/m)?.[1];
if (!version) throw new Error("CHANGELOG.md: no released version found");

export default defineConfig({
  title: "tsbox",
  description: "Run TypeScript (Deno) in isolation – like Docker, but for scripts.",
  lang: "en-US",
  // Served from https://rif223.github.io/tsbox/. Change to "/" for a custom domain.
  base: "/tsbox/",
  cleanUrls: true,
  lastUpdated: true,
  srcExclude: ["README.md"],

  head: [
    ["link", { rel: "icon", type: "image/svg+xml", href: "/tsbox/logo.svg" }],
    ["meta", { name: "theme-color", content: "#2f6fde" }],
    ["meta", { property: "og:type", content: "website" }],
    ["meta", { property: "og:title", content: "tsbox – run TypeScript in isolation" }],
    ["meta", {
      property: "og:description",
      content:
        "Like Docker, but for scripts: gVisor or Firecracker sandboxes, hard limits and capability-based SDKs for Deno.",
    }],
  ],

  markdown: {
    lineNumbers: false,
  },

  themeConfig: {
    logo: "/logo.svg",
    siteTitle: "tsbox",

    nav: [
      { text: "Guide", link: "/guide/what-is-tsbox", activeMatch: "/guide/" },
      { text: "SDKs", link: "/sdks/", activeMatch: "/sdks/" },
      { text: "Reference", link: "/reference/cli", activeMatch: "/reference/" },
      { text: "Operations", link: "/operations/daemon", activeMatch: "/operations/" },
      { text: "Security", link: "/security/", activeMatch: "/security/" },
      { text: "Ecosystem", link: "/ecosystem/", activeMatch: "/ecosystem/" },
      {
        text: `v${version}`,
        items: [
          { text: "Internals", link: "/internals/architecture" },
          { text: "Changelog", link: "/changelog" },
          { text: "Releases", link: `${repo}/releases` },
          { text: "Contributing", link: "/contributing" },
        ],
      },
    ],

    sidebar: {
      "/guide/": [
        {
          text: "Introduction",
          items: [
            { text: "What is tsbox?", link: "/guide/what-is-tsbox" },
            { text: "Installation", link: "/guide/installation" },
            { text: "Quick start", link: "/guide/quick-start" },
            { text: "Core concepts", link: "/guide/concepts" },
          ],
        },
        {
          text: "Writing scripts",
          items: [
            { text: "Scripts and @tsbox/core", link: "/guide/scripts" },
            { text: "Using SDKs and grants", link: "/guide/sdks-and-grants" },
            { text: "Parameters and secrets", link: "/guide/params-and-secrets" },
            { text: "Editor setup and type checking", link: "/guide/editor-setup" },
            { text: "JavaScript runtimes", link: "/guide/runtimes" },
          ],
        },
        {
          text: "Running boxes",
          items: [
            { text: "Drivers and isolation", link: "/guide/drivers" },
            { text: "Limits", link: "/guide/limits" },
            { text: "Restarts and lifecycle", link: "/guide/lifecycle" },
            { text: "Health checks", link: "/guide/health-checks" },
            { text: "Managing boxes", link: "/guide/managing-boxes" },
            { text: "Projects (tsbox.json)", link: "/guide/projects" },
            { text: "Incoming HTTP (gateway)", link: "/guide/http-gateway" },
            { text: "Triggers: HTTP, cron, queues", link: "/guide/triggers" },
            { text: "WebSockets", link: "/guide/websockets" },
            { text: "Messages and events", link: "/guide/messages-and-events" },
          ],
        },
        {
          text: "Embedding",
          items: [
            { text: "Go library", link: "/guide/go-library" },
            { text: "Go client for tsboxd", link: "/guide/go-client" },
          ],
        },
        {
          text: "Help",
          items: [
            { text: "Platforms", link: "/guide/platforms" },
            { text: "Troubleshooting", link: "/guide/troubleshooting" },
            { text: "FAQ", link: "/guide/faq" },
          ],
        },
      ],
      "/sdks/": [
        {
          text: "SDKs",
          items: [
            { text: "Overview", link: "/sdks/" },
            { text: "@tsbox/core", link: "/sdks/core" },
          ],
        },
        {
          text: "Bundled SDKs",
          items: [
            { text: "@tsbox/log", link: "/sdks/log" },
            { text: "@tsbox/kv", link: "/sdks/kv" },
            { text: "@tsbox/http", link: "/sdks/http" },
            { text: "@tsbox/inbox", link: "/sdks/inbox" },
            { text: "@tsbox/cron", link: "/sdks/cron" },
            { text: "@tsbox/serve", link: "/sdks/serve" },
            { text: "@tsbox/echo (template)", link: "/sdks/echo" },
          ],
        },
        {
          text: "Building SDKs",
          items: [
            { text: "Writing your own SDK", link: "/sdks/writing-an-sdk" },
            { text: "Manifest (tsbox-sdk.json)", link: "/sdks/manifest" },
            { text: "External providers", link: "/sdks/external-providers" },
            { text: "Built-in providers (Go)", link: "/sdks/go-providers" },
            { text: "Installing and sharing", link: "/sdks/installing" },
          ],
        },
      ],
      "/reference/": [
        {
          text: "Reference",
          items: [
            { text: "CLI", link: "/reference/cli" },
            { text: "tsbox.json", link: "/reference/tsbox-json" },
            { text: "Environment variables", link: "/reference/environment" },
            { text: "Exit codes and reasons", link: "/reference/exit-codes" },
            { text: "Events", link: "/reference/events" },
            { text: "HTTP API (tsboxd)", link: "/reference/http-api" },
            { text: "Metrics", link: "/reference/metrics" },
            { text: "Go API", link: "/reference/go-api" },
            { text: "Frame protocol", link: "/reference/protocol" },
            { text: "SDK error codes", link: "/reference/sdk-errors" },
            { text: "Units and formats", link: "/reference/units" },
          ],
        },
      ],
      "/operations/": [
        {
          text: "Operations",
          items: [
            { text: "Running tsboxd", link: "/operations/daemon" },
            { text: "Rootfs and profiles", link: "/operations/profiles" },
            { text: "Snapshot starts", link: "/operations/snapshots" },
            { text: "Firecracker", link: "/operations/firecracker" },
            { text: "Gateway in production", link: "/operations/gateway" },
            { text: "Monitoring", link: "/operations/monitoring" },
            { text: "Multi-tenant setups", link: "/operations/tenants" },
            { text: "kv storage", link: "/operations/kv-storage" },
            { text: "State and files", link: "/operations/state" },
          ],
        },
      ],
      "/security/": [
        {
          text: "Security",
          items: [
            { text: "Overview", link: "/security/" },
            { text: "Threat model and invariants", link: "/security/model" },
            { text: "Known limits", link: "/security/limits" },
            { text: "Hardening checklist", link: "/security/hardening" },
          ],
        },
      ],
      "/ecosystem/": [
        {
          text: "Ecosystem",
          items: [
            { text: "Overview", link: "/ecosystem/" },
            { text: "Boxhand (web UI)", link: "/ecosystem/boxhand" },
            { text: "Boxhand-Agent", link: "/ecosystem/boxhand-agent" },
          ],
        },
      ],
      "/internals/": [
        {
          text: "Internals",
          items: [
            { text: "Architecture", link: "/internals/architecture" },
            { text: "Design decisions", link: "/internals/design-decisions" },
            { text: "Benchmarks", link: "/internals/benchmarks" },
            { text: "Testing", link: "/internals/testing" },
          ],
        },
      ],
    },

    socialLinks: [{ icon: "github", link: repo }],

    editLink: {
      pattern: `${repo}/edit/main/website/:path`,
      text: "Edit this page on GitHub",
    },

    search: {
      provider: "local",
    },

    outline: { level: [2, 3] },

    footer: {
      message: "Released under the Apache License 2.0.",
      copyright: "Copyright © 2026 rif223",
    },
  },
});
