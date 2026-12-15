import type { LandingDict } from "./types";
import { ptBrDemoCopy } from "./demo-pt-br";

export const ptBrSiteCopy: Pick<LandingDict, "site" | "home" | "demo" | "meta"> = {
  demo: ptBrDemoCopy,
  meta: {
    home: {
      title: "Multica — O espaço de trabalho em equipe para agentes de programação",
      description:
        "O espaço de trabalho em equipe para agentes de programação. Conecte Antigravity, Claude Code, Codex e outros agentes a um único quadro compartilhado — execute tarefas recorrentes de engenharia e revise cada resultado.",
      ogTitle: "Multica — O espaço de trabalho em equipe para agentes de programação",
      ogDescription: "Um quadro compartilhado para sua equipe e os agentes de programação que você já usa. Com hospedagem própria ou na nuvem.",
    },
    about: {
      title: "Sobre",
      description:
        "Conheça o Multica — agente de informação e computação multiplexadas. Um espaço de trabalho em equipe para agentes de programação, com código-fonte disponível.",
      ogTitle: "Sobre o Multica",
      ogDescription: "A história do Multica e por que estamos criando o espaço de trabalho em equipe para agentes de programação.",
    },
    changelog: {
      title: "Histórico de alterações",
      description: "Confira as novidades do Multica — os recursos, as melhorias e as correções mais recentes.",
      ogTitle: "Histórico de alterações | Multica",
      ogDescription: "Atualizações e lançamentos mais recentes do Multica.",
    },
    contactSales: {
      title: "Fale com a equipe de vendas",
      description: "Converse com a equipe do Multica sobre como reunir sua equipe de engenharia e seus agentes de programação em um único espaço de trabalho.",
      ogTitle: "Fale com a equipe de vendas — Multica",
      ogDescription: "Conte um pouco sobre sua equipe. Responderemos em até três dias úteis.",
    },
    download: {
      title: "Baixar o Multica",
      description: "Baixe o Multica para macOS, Windows ou Linux — ou instale a CLI para servidores e máquinas de desenvolvimento remotas.",
      ogTitle: "Baixar o Multica",
      ogDescription: "Baixe o aplicativo Desktop do Multica com o Daemon incluído ou instale a CLI para servidores e máquinas de desenvolvimento remotas.",
    },
    licensing: {
      title: "Licenciamento",
      description:
        "Veja exemplos de situações comuns para entender quando você pode usar o Multica gratuitamente e quando precisa de uma licença comercial.",
      ogTitle: "Licenciamento — Multica",
      ogDescription:
        "Você pode hospedar o Multica gratuitamente na infraestrutura da sua organização para uso interno. Para oferecê-lo a terceiros como serviço hospedado, é necessário ter uma licença comercial.",
    },
    pricing: {
      title: "Preços",
      description: "Plano Free para equipes pequenas, Pro e Business por membro e Enterprise para segurança e hospedagem própria. Todos os planos incluem agentes ilimitados.",
      ogTitle: "Preços — Multica",
      ogDescription: "Pague pela sua equipe. Execute quantos agentes quiser.",
    },
    privacy: {
      title: "Política de privacidade",
      description: "Como o Multica coleta, usa e protege informações pessoais em multica.ai e no Multica Cloud.",
      ogTitle: "Política de privacidade — Multica",
      ogDescription: "Como o Multica coleta, usa e protege informações pessoais.",
    },
    terms: {
      title: "Termos de serviço",
      description: "Os termos que regem seu uso do serviço hospedado do Multica em multica.ai.",
      ogTitle: "Termos de serviço — Multica",
      ogDescription: "Os termos de uso do serviço hospedado do Multica.",
    },
  },
  site: {
    nav: {
      product: "Produto",
      solutions: "Soluções",
      resources: "Recursos",
      customers: "Clientes",
      pricing: "Preços",
      documentation: "Documentação",
      changelog: "Histórico de alterações",
      useCases: "Casos de uso",
      blog: "Blog",
      download: "Baixar",
      company: "Empresa",
      about: "Sobre",
      careers: "Carreiras",
      press: "Imprensa e marca",
      contactSales: "Fale com a equipe de vendas",
      trust: "Confiança",
      security: "Segurança",
      licensing: "Licenciamento",
      privacy: "Privacidade",
      terms: "Termos",
    },
    header: {
      home: "Página inicial do Multica",
      navigation: "Navegação principal",
      docs: "Docs",
      menu: "Menu",
      githubStars: "GitHub, {count} estrelas",
      logIn: "Entrar",
      getStarted: "Começar",
      dashboard: "Painel",
    },
    footer: {
      tagline: "O espaço de trabalho em equipe para agentes de programação.",
      navigation: "Rodapé",
      language: "Idioma",
      copyright: "© {year} Multica. Todos os direitos reservados.",
      starTurns: "Juntos, todos já fizeram a estrela girar {count} vezes com um sopro",
    },
    localeSuggestion: {
      message: "O Multica está disponível em português do Brasil.",
      action: "Ver em português",
      dismiss: "Dispensar",
    },
    cta: {
      title: "Coloque seu primeiro agente para trabalhar hoje mesmo",
      lead: "Conecte os agentes que você já usa e atribua a um deles sua primeira tarefa.",
      getStarted: "Começar",
      bookDemo: "Agendar uma demonstração",
    },
  },
  home: {
    hero: {
      headline: "O espaço de trabalho em equipe para seus agentes de programação.",
      lead: "Conecte Antigravity, Claude Code, Codex e outros agentes a um único quadro compartilhado. Execute correções de bugs, revisões de PRs e verificações agendadas em segundo plano — sua equipe revisa cada resultado.",
      download: "Baixar",
      downloadFor: "Baixar para {os}",
      alsoFor: "Também disponível para {platforms}",
      bookDemo: "Agendar uma demonstração",
      workflowGroup: "Fluxo de trabalho",
      workflows: {
        ship: {
          label: "Lançar um recurso",
          short: "Lançar",
          description:
            "Um quadro de projeto do Multica gerenciado por um fluxo de trabalho: uma tarefa passa pelas etapas Especificação, Desenvolvimento, Revisão de código, Aprovação e Lançamento, sendo repassada, nessa ordem, a um agente de planejamento, um agente de programação, um agente de revisão e uma pessoa da equipe",
        },
        triage: {
          label: "Fazer a triagem e corrigir bugs",
          short: "Triagem",
          description:
            "Um quadro de projeto do Multica para triagem de bugs gerenciado por um fluxo de trabalho: uma automação registra os relatos na Caixa de entrada, e a tarefa passa pelas etapas Reprodução, Correção, Resposta e Resolução, sendo repassada, nessa ordem, a um agente de triagem, um agente de QA e um agente de programação",
        },
        checks: {
          label: "Verificações noturnas",
          short: "Verificações",
          description:
            "Um quadro de projeto do Multica para verificações agendadas de engenharia: uma automação registra as falhas ocorridas durante a noite em Agendadas, e a tarefa passa pelas etapas Investigação, Correção, Revisão e Integração, com uma pessoa aprovando o pull request",
        },
      },
    },
    logoWall: { title: "Usado por pessoas destas empresas e universidades" },
    features: {
      title: "Feito para equipes de engenharia que usam agentes de programação",
      items: {
        runtimes: {
          title: "Funciona nas máquinas da sua equipe",
          body: "Conecte um notebook ou servidor da equipe com um único comando. O Multica detecta automaticamente Antigravity, Claude Code, Codex e outros agentes. Os sandboxes gerenciados na nuvem chegam em breve.",
          alt: "A página de Runtimes mostra duas máquinas da equipe com as ferramentas de programação detectadas em cada uma, além do Multica Cloud marcado como Em breve",
        },
        workflows: {
          title: "Os fluxos de trabalho repassam a tarefa a cada etapa",
          body: "Defina um responsável para cada status. Ao mover uma tarefa para a etapa seguinte, você a repassa ao agente ou à pessoa da equipe responsável por essa etapa.",
          alt: "O fluxo de trabalho Lançar um recurso: a etapa Especificação é atribuída a Lead Agent, Desenvolvimento a Backend Agent, Revisão de código a QA Agent e Aprovação a Mia Chen, seguida da etapa Lançamento, com as configurações de repasse da etapa Desenvolvimento abertas",
        },
        chat: {
          title: "Mencione um agente no Chat",
          body: "No Slack, Lark, DingTalk, WeCom, Telegram ou WeChat. O agente lê a conversa, registra a tarefa e começa a trabalhar.",
          alt: "Um canal de Chat da equipe em que Mia menciona Backend Agent para relatar falhas nas exportações, e o agente responde no canal com um link para a tarefa que registrou no Multica e na qual está trabalhando",
        },
        autopilots: {
          title: "As automações executam verificações recorrentes em segundo plano",
          body: "A triagem no Sentry, os testes intermitentes e as atualizações de dependências são executados conforme o agendamento, mesmo com os notebooks fechados — e os resultados ficam prontos para sua equipe revisar.",
          alt: "A lista de automações com cinco tarefas agendadas, cada uma com seu agente e sua próxima execução",
        },
        skills: {
          title: "Skills compartilhadas por toda a equipe",
          body: "Registre uma única vez como sua equipe realiza uma atividade e todos os agentes seguirão essas instruções.",
          alt: "A lista de Skills com cinco Skills criadas pela equipe, cada uma com os agentes que a utilizam",
        },
      },
    },
    agents: {
      lead: "Você não precisa aprender a usar um novo agente.",
      title: "Traga os que você já usa.",
      all: "Todos os 31 agentes",
    },
    updates: {
      eyebrow: "Histórico de alterações",
      title: "Lançamentos recentes.",
      latest: "Mais recente",
      more: "Mais {count}",
      all: "Todos os lançamentos",
    },
  },
};
