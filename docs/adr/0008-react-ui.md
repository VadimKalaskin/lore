# ADR-0008: React for the web UI

- Status: accepted
- Supersedes the unrecorded choice of Preact made when the UI was first built.

## Context

The web UI (`web/`, about 3,600 lines of TSX) was built with Preact to keep it small. The UI ships inside the
binary and loads from `127.0.0.1`, so the framework's size does not matter: the bundle is dominated by
Cytoscape. In an open-source project the framework choice matters for contributors, and Preact's major
updates (11.x removed `JSX.CSSProperties`) need their own attention.

## Decision

Use React 19 (`react`, `react-dom/client`) with `@vitejs/plugin-react`, Vite and TypeScript.

The migration was mechanical:

- `class` → `className`, `onInput` → `onChange`, `autofocus` → `autoFocus`, kebab-case SVG attributes →
  camelCase;
- `ComponentChildren` → `ReactNode`, `render()` → `createRoot().render()`;
- the Timeline's wheel zoom uses a native non-passive `wheel` listener, because React registers wheel
  handlers as passive and `preventDefault()` there would not stop the page from scrolling.

## Consequences

- The UI uses the most widely known component model, which makes contributions easier.
- The bundle grows by about 60 KB gzipped. That is irrelevant for a UI served from localhost.
- The REST API, MCP and the Go code are unaffected.
