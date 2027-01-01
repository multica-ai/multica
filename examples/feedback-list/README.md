# Beacon Feedback

The sample app for the [First project tutorial](https://multica.ai/docs/first-project-tutorial): a small feedback list with no dependencies beyond Node.js 18+. All records are fictional. It has no CSV export on purpose; adding one is the exercise.

## Features

- Lists customer feedback records from `feedback.json`.
- Filters by **Status**, **Category**, and free-text **Search** via `GET /api/feedback`.
- Displays live matching count (`Showing X of Y items`).

## Run Locally

```bash
npm start
# Serves at http://127.0.0.1:4173 (override with PORT=4180 npm start)
```

## Run Tests

```bash
npm test
```

## Project Structure

- `server.mjs` — HTTP server serving static assets and `/api/feedback`
- `src/filter.mjs` — Shared feedback loading and filtering helpers
- `feedback.json` — Feedback records
- `public/` — Web UI (`index.html`, `styles.css`, `app.js`)
- `tests/app.test.mjs` — Node test runner suite
