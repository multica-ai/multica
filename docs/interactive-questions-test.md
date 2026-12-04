# Perguntas interativas no Multica

## Abrir a build de teste

No macOS, abra [open-question-test.command](../apps/desktop/scripts/open-question-test.command) pelo Finder ou pelo terminal. A build usa o Multica Cloud por padrão. Entre e selecione o workspace de teste desejado. O login por e-mail usa o formulário do Desktop. O botão do Google abre a autorização no navegador e devolve a sessão por uma porta local temporária.

Os perfis **Multica Questions Cloud** e **Multica Questions Local** têm armazenamento separado. O launcher usa a build do checkout e desativa o gerenciamento do daemon, atualizações automáticas e registro do protocolo `multica://`. Para uma validação no Cloud que executa um agente, escolha uma issue de teste e um runtime autorizado já conectado ao Cloud.

Para reconstruir, use Node 22 ou superior e pnpm 10.28.2 no checkout:

```sh
pnpm install --frozen-lockfile
pnpm exec install-electron
pnpm --filter @multica/desktop exec electron-vite build
./apps/desktop/scripts/open-question-test.command
```

## Reproduzir com a API local

Execute no worktree do patch. O ambiente gerenciado cria banco, portas e workspace locais. O teste usa um runtime simulado na API para receber e concluir as tarefas, sem executar CLI de agente.

```sh
pnpm exec playwright install chromium
make up C=api,web ARGS="--ephemeral --name multica-questions"
make env-exec ARGS="-- pnpm exec playwright test e2e/interactive-questions.spec.ts"
```

O teste cobre `multica-question`, `AskUserQuestion`, o Markdown de `grill-me` e o Markdown numerado por prioridade. Para cada formato, começa numa issue com seis perguntas. Verifica a rodada substituída, a validação dos campos, a retenção do rascunho após erro, um único comentário atribuído ao membro e o recebimento da resposta em uma nova tarefa. Depois repete o envio no Chat 1:1.

Para apontar a build para o ambiente local, descubra as portas com `make status` e use as URLs exibidas:

```sh
MULTICA_DESKTOP_TEST_API_URL=http://localhost:18401 \
MULTICA_DESKTOP_TEST_APP_URL=http://localhost:13321 \
./apps/desktop/scripts/open-question-test.command
```

## Publicar uma rodada com `multica-question`

Peça a um agente de teste para publicar o bloco abaixo como comentário da issue. No Chat 1:1, peça o bloco na mensagem final. Use um ID novo para cada rodada. Inclua todas as decisões altas e críticas conhecidas em `questions` e registre as médias e baixas já decididas em `decided`. A recomendação é opcional. O app acrescenta **Outra resposta** como última opção, inclusive quando `options` está vazio.

````md
```multica-question
{
  "version": 1,
  "id": "teste-perguntas-01",
  "questions": [
    {
      "id": "escopo", "prompt": "Qual escopo?", "priority": "critical", "mode": "single",
      "options": [{"id": "mvp", "label": "MVP"}, {"id": "completo", "label": "Completo"}],
      "recommendation": "MVP"
    },
    {
      "id": "superficies", "prompt": "Onde validar?", "priority": "high", "mode": "multiple",
      "options": [{"id": "issue", "label": "Issue"}, {"id": "chat", "label": "Chat"}]
    },
    {
      "id": "restricao", "prompt": "Qual restrição local?", "priority": "critical", "mode": "single",
      "options": []
    },
    {
      "id": "tema", "prompt": "Qual tema usar?", "priority": "high", "mode": "single",
      "options": [{"id": "sistema", "label": "Sistema"}, {"id": "escuro", "label": "Escuro"}]
    },
    {
      "id": "evidencias", "prompt": "Quais evidências guardar?", "priority": "high", "mode": "multiple",
      "options": [{"id": "log", "label": "Log"}, {"id": "captura", "label": "Captura de tela"}]
    },
    {
      "id": "revisao", "prompt": "Como encaminhar para revisão?", "priority": "critical", "mode": "single",
      "options": [{"id": "solicitar", "label": "Solicitar revisão ao membro autorizado"}]
    }
  ],
  "decided": [
    {"id": "transporte", "prompt": "Qual API usar?", "priority": "medium", "answer": "API atual de mensagens"},
    {"id": "ordem", "prompt": "Como numerar as perguntas?", "priority": "low", "answer": "Pela ordem da rodada"}
  ]
}
```
````

Use um único bloco JSON fechado por mensagem. A versão 1 aceita até 24 perguntas interativas, 24 decisões registradas e 12 opções por pergunta. IDs de perguntas e opções devem ser únicos em suas listas. `other` é reservado. Uma nova rodada válida do mesmo agente substitui rodadas anteriores na conversa. Em uma issue com mais de um agente, cada agente tem sua rodada.

## Publicar perguntas de uma skill

O Web e o Desktop reconhecem estes formatos no comentário ou na mensagem final do agente. O cartão fica disponível após a conclusão da mensagem. Se a mensagem tiver um bloco `multica-question`, ele define a rodada.

### `grill-me` com saída em Markdown

Mantenha a abertura `❓ **Q1** - **Título**: Pergunta` e a recomendação `➡️ …` em um parágrafo próprio. Para reunir perguntas em uma rodada, incremente o número e separe os blocos com `---`. Uma lista simples gera rádios. Uma lista com `- [ ]` em todas as opções gera checkboxes. Sem lista, o cartão oferece a recomendação e **Outra resposta**.

```md
❓ **Q1** - **Escopo**: Qual entrega devemos testar?

- MVP
- Entrega completa

➡️ MVP

---

❓ **Q2** - **Cobertura**: Quais superfícies devemos validar?

- [ ] Issue
- [ ] Chat

➡️ Validar as duas.
```

Também é possível publicar perguntas como `## 6. Onde validar? · Alta`, seguidas de opções `- A — Desktop`, `- B — Web` e um parágrafo `**Recomendação**: A.`. Use `Alta` ou `Crítica` para cada pergunta. Escreva as decisões médias e baixas em uma seção separada ou use `decided` no `multica-question` para incluí-las no cartão.

### Skills que usam `AskUserQuestion`

Nas instruções do agente no Multica, inclua este texto para skills que pedem a ferramenta, inclusive versões de `grill-me` que delegam a ela:

> Quando uma skill pedir `AskUserQuestion`, publique os argumentos JSON em um único bloco de código com linguagem `AskUserQuestion`, no comentário ou na mensagem final. Inclua todas as perguntas desta rodada e encerre o turno. Na próxima mensagem do membro, use as respostas para continuar.

````md
```AskUserQuestion
{
  "questions": [
    {
      "header": "Escopo",
      "question": "Qual entrega devemos testar?",
      "multiSelect": false,
      "options": [
        {"label": "MVP (Recomendado)", "description": "Valida o fluxo principal"},
        {"label": "Entrega completa", "description": "Inclui os fluxos secundários"}
      ]
    },
    {
      "header": "Cobertura",
      "question": "Quais superfícies devemos validar?",
      "multiSelect": true,
      "options": [{"label": "Issue"}, {"label": "Chat"}]
    }
  ]
}
```
````

`multiSelect: true` gera checkboxes. A primeira opção com sufixo `(Recommended)` ou `(Recomendado)` aparece como recomendação. O bloco precisa ser publicado no texto da mensagem para virar cartão. A resposta inicia uma nova execução pela API de mensagens.

## Conferir o envio e a retomada

Selecione as respostas e clique **Enviar respostas** uma vez. Confira que a mensagem cita os IDs da rodada, da origem, das perguntas e das escolhas e que a nova execução recebe o texto. Na issue, confirme também o vínculo de resposta com o comentário do agente.

O envio usa o fluxo atual de mensagens. No Chat, o bloqueio se baseia nas mensagens sincronizadas e no envio em andamento neste cliente. A API atual do Chat não oferece deduplicação global entre clientes. Em issues, a API aceita a chave de idempotência da rodada por autor. O rascunho fica disponível durante a sessão da conversa para uma nova tentativa.

O agente deve encerrar o turno depois de publicar as perguntas e continuar quando receber a resposta. **Deliver exige aprovação explícita da revisão pelo membro autorizado.** Enviar respostas registra as decisões da rodada.
