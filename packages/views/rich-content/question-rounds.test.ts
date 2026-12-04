// @vitest-environment node

import { describe, expect, it } from "vitest";
import { questionAnswerHeader } from "@multica/core/markdown/question-round";
import { indexQuestionRounds } from "./question-rounds";

const multicaRound = [
  "```multica-question",
  '{"version":1,"id":"plan","questions":[{"id":"scope","prompt":"Which scope?","priority":"high","mode":"single","options":[]}]}',
  "```",
].join("\n");

const askUserQuestion = [
  "```AskUserQuestion",
  JSON.stringify({ questions: [
    {
      question: "Which scope?",
      header: "Scope",
      options: [
        { label: "MVP (Recommended)", description: "Keep the first release small" },
        { label: "Full release", description: "Include every surface" },
      ],
      multiSelect: false,
    },
    { question: "Which checks?", options: [{ label: "Logs" }, { label: "Screenshots" }], multiSelect: true },
  ] }),
  "```",
].join("\n");

const grillingRound = `A note before the round.

❓ **Q6** - **Scope**: Should we start with the MVP?

➡️ Start with the MVP.

---

❓ **Q7** - **Checks**: Which checks should we run?

- [ ] Logs
- [ ] Screenshots

➡️ Run both checks.

A note after the round.`;

const priorityRound = `## 6. Onde validar? · Crítica
Considere os dois clientes e o [guia](https://example.com/guide).

- **A — Desktop:** confira a janela.
- **B — Web:** confira a conversa.

**Recomendação** **A** — comece pelo Desktop.
**Resposta livre**: escreva sua resposta.

---

## 7. Qual tema usar? · Alta

- **A — Sistema**
- **B — Escuro**

**Recomendação**: A.

**Resposta livre**: escreva sua resposta.

## Como responder

Escolha uma opção.`;

const agent = (content: string, id = "agent-message") => ({ id, content, roundAuthor: "agent" });

describe("question rounds in agent messages", () => {
  it("preserves the explicit Multica format and prefers it to recognizable Markdown", () => {
    const message = agent(`${multicaRound}\n\n${grillingRound}\n\n${askUserQuestion}`);
    const round = indexQuestionRounds([message]).get(message.id);
    expect(round?.round.id).toBe("plan");
    expect(round?.displayContent).toBeUndefined();
  });

  it("uses AskUserQuestion options, descriptions, recommendation and multiSelect", () => {
    const message = agent(askUserQuestion);
    const round = indexQuestionRounds([message]).get(message.id)?.round;
    expect(round?.questions).toMatchObject([
      {
        id: "q1",
        prompt: "Which scope?",
        mode: "single",
        recommendation: "MVP",
        options: [{ id: "option-1", label: "MVP — Keep the first release small" }, { label: "Full release — Include every surface" }],
      },
      {
        id: "q2",
        prompt: "Which checks?",
        mode: "multiple",
        options: [{ label: "Logs" }, { label: "Screenshots" }],
      },
    ]);
  });

  it("detects the grill-me template and preserves surrounding prose", () => {
    const message = agent(grillingRound);
    const source = indexQuestionRounds([message]).get(message.id);
    expect(source?.round.questions).toMatchObject([
      { id: "q6", mode: "single", recommendation: "Start with the MVP.", options: [{ label: "Start with the MVP." }] },
      { id: "q7", mode: "multiple", options: [{ label: "Logs" }, { label: "Screenshots" }] },
    ]);
    expect(source?.displayContent?.startsWith("A note before the round.\n\n")).toBe(true);
    expect(source?.displayContent?.endsWith("\n\nA note after the round.")).toBe(true);
    expect(source?.displayContent).not.toContain("❓");
  });

  it("detects a numbered priority round with lettered choices", () => {
    const message = agent(priorityRound);
    const source = indexQuestionRounds([message]).get(message.id);
    expect(source?.round.questions).toMatchObject([
      {
        id: "q6", prompt: "Onde validar?\n\nConsidere os dois clientes e o guia (https://example.com/guide).", priority: "critical",
        mode: "single", recommendation: "A — comece pelo Desktop.",
        options: [{ id: "option-1", label: "A — Desktop: confira a janela." }, { label: "B — Web: confira a conversa." }],
      },
      { id: "q7", prompt: "Qual tema usar?", priority: "high", recommendation: "A." },
    ]);
    expect(source?.displayContent).toContain("## Como responder");
    expect(source?.displayContent).not.toContain("Resposta livre");
  });

  it.each([
    "Do you prefer option A or B?",
    "> " + grillingRound.replaceAll("\n", "\n> "),
    "````md\n" + grillingRound + "\n````",
    grillingRound.replace("➡️ Run both checks.", ""),
    grillingRound.replace("❓ **Q7**", "❓ **Q6**"),
    grillingRound.replace("Should we start with the MVP?", "![missing context](https://example.com/context.png)"),
    grillingRound.replace("- [ ] Logs", "- Logs"),
    priorityRound.replace("**Recomendação**: A.", ""),
    askUserQuestion.slice(0, -3),
    askUserQuestion.replace('"multiSelect":true', '"multiSelect":"yes"'),
    askUserQuestion.replace("AskUserQuestion", "json"),
    `${askUserQuestion}\n\n${askUserQuestion}`,
  ])("keeps ambiguous, malformed or quoted content as Markdown (%#)", (content) => {
    expect(indexQuestionRounds([agent(content)]).size).toBe(0);
  });

  it("keeps member posts as Markdown and reuses replacement and answer tracking across formats", () => {
    const first = agent(multicaRound, "explicit");
    const second = agent(grillingRound, "grill");
    const third = agent(askUserQuestion, "ask");
    const initial = indexQuestionRounds([first, second, third]);
    const header = questionAnswerHeader(initial.get("ask")!.round.id, "ask");
    const indexed = indexQuestionRounds([
      first, second, third,
      { id: "member", content: grillingRound, replyTo: "ask" },
      { id: "receipt", content: header, replyTo: "ask" },
    ], true);
    expect([...indexed].map(([id, source]) => [id, source.status])).toEqual([
      ["explicit", "superseded"], ["grill", "superseded"], ["ask", "answered"],
    ]);
  });
});
