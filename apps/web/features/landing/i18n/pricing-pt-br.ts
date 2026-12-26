import type { PricingDict } from "./types";

export const ptBrPricingCopy: PricingDict = {
  eyebrow: "Preços",
  title: "Pague pela sua equipe. Execute quantos agentes quiser.",
  lead: "Todos os planos incluem agentes ilimitados nos seus próprios runtimes. As execuções que você inicia por conta própria ficam fora da contagem. Use Claude Code, Codex ou qualquer agente de programação que você já usa.",
  launchOffer: { badge: "Oferta de lançamento", text: "30% de desconto no primeiro ano dos planos anuais até {date}" },
  billing: { label: "Período de cobrança", yearly: "Anual", monthly: "Mensal", save: "Economize 20%" },
  recommended: "Recomendado",
  included: "Incluído",
  notIncluded: "Não incluído",
  yearlyNote: "{price} com cobrança mensal",
  monthlyNote: "{price} por mês com cobrança anual",
  firstYear: "{price} no primeiro ano",
  plans: {
    free: {
      name: "Free",
      audience: "Para quem está começando, por conta própria ou em equipe pequena.",
      cadence: "para sempre",
      cta: "Começar",
      ctaNote: "Sem cartão de crédito",
      includes: "Inclui",
      features: [
        { label: "Até 2 membros" },
        { label: "Agentes, runtimes, squads e skills ilimitados" },
        { label: "Tarefas, projetos e histórico de execuções ilimitados" },
        { label: "200 execuções de automações por mês" },
        { label: "100 chamadas de aplicativos por mês" },
        { label: "1 GB de armazenamento de arquivos" },
        { label: "Painel de uso com histórico de 30 dias" },
      ],
    },
    pro: {
      name: "Pro",
      audience: "Menos limites para equipes que fazem entregas todos os dias.",
      cadence: "por membro por mês",
      cta: "Começar",
      ctaNote: "Cancele quando quiser",
      includes: "Tudo do Free, mais",
      features: [
        { label: "Membros ilimitados" },
        { label: "1.000 execuções de automações por membro por mês" },
        { label: "500 chamadas de aplicativos por membro por mês" },
        { label: "10 GB de armazenamento por membro" },
        { label: "Painel de uso com histórico de 90 dias" },
      ],
    },
    business: {
      name: "Business",
      audience: "Controle quem pode ver e executar o quê à medida que sua equipe cresce.",
      cadence: "por membro por mês",
      cta: "Iniciar teste de 14 dias",
      ctaNote: "Sem cartão de crédito ·",
      ctaNoteLink: "Fale com a equipe de vendas",
      includes: "Tudo do Pro, mais",
      features: [
        { label: "Projetos privados" },
        { label: "Até 50 convidados grátis" },
        { label: "Acesso a agentes e runtimes para membros específicos" },
        { label: "Contas de aplicativos da equipe" },
        { label: "3.000 execuções de automações por membro por mês" },
        { label: "1.500 chamadas de aplicativos por membro por mês" },
        { label: "100 GB de armazenamento por membro" },
        { label: "Painel de uso com histórico de 365 dias" },
      ],
    },
    enterprise: {
      name: "Enterprise",
      audience: "Para necessidades de segurança, conformidade e hospedagem própria.",
      cadence: "contrato anual",
      cta: "Fale com a equipe de vendas",
      ctaNote: "Multica Cloud ou hospedagem própria",
      includes: "Tudo do Business, mais",
      features: [
        { label: "SSO via SAML e provisionamento via SCIM" },
        { label: "Registro de auditoria" },
        { label: "Políticas de retenção e exclusão de dados" },
        { label: "Lista de IPs permitidos" },
        { label: "Identidade visual e domínio personalizados" },
        { label: "Hospedagem própria" },
        { label: "Pagamento por fatura e suporte dedicado" },
      ],
    },
  },
  customPrice: "Sob consulta",
  selfHost: {
    title: "Vai hospedar o Multica na sua infraestrutura?",
    body: "A edição Community é gratuita para uso interno na sua organização. O Enterprise inclui SSO, registro de auditoria, identidade visual personalizada e suporte para sua instalação.",
    contactSales: "Fale com a equipe de vendas",
    licensing: "Licenciamento",
  },
  compare: {
    title: "Compare os planos",
    lead: "Todos os planos incluem agentes ilimitados. O Pro amplia os limites de uso e o Business oferece mais controle de acesso.",
    groups: [
      {
        title: "Equipe",
        rows: [
          { label: "Membros", cells: ["Até 2", "Sem limite", "Sem limite", "Sem limite"] },
          { label: "Convidados", hint: "Visualizam e comentam de graça, sem ocupar uma vaga", cells: [false, false, "Até 50", "Sob consulta"] },
          { label: "Tarefas, projetos e histórico de execuções", cells: ["Sem limite", "Sem limite", "Sem limite", "Sem limite"] },
          { label: "Armazenamento de arquivos", cells: ["1 GB", "10 GB por membro", "100 GB por membro", "Sob consulta"] },
        ],
      },
      {
        title: "Agentes e automação",
        rows: [
          { label: "Agentes, runtimes, squads e skills", cells: ["Sem limite", "Sem limite", "Sem limite", "Sem limite"] },
          { label: "Execuções que você inicia por conta própria", cells: ["Sem limite", "Sem limite", "Sem limite", "Sem limite"] },
          {
            label: "Execuções de automações",
            hint: "Limite compartilhado por todo o espaço de trabalho",
            cells: ["200 por mês", "1.000 por membro por mês", "3.000 por membro por mês", "Sob consulta"],
          },
          { label: "Execuções extras de automações", cells: [false, "US$ 10 por 1.000", "US$ 10 por 1.000", "Sob consulta"] },
          {
            label: "Chamadas de aplicativos",
            hint: "Chamadas que os agentes fazem nos aplicativos conectados",
            cells: ["100 por mês", "500 por membro por mês", "1.500 por membro por mês", "Sob consulta"],
          },
        ],
      },
      {
        title: "Análises",
        rows: [
          { label: "Histórico do painel de uso", cells: ["30 dias", "90 dias", "365 dias", "Sob consulta"] },
        ],
      },
      {
        title: "Acesso e controle",
        rows: [
          { label: "Projetos privados", cells: [false, false, true, true] },
          { label: "Acesso a agentes para membros específicos", cells: [false, false, true, true] },
          { label: "Compartilhamento de runtimes com membros específicos", cells: [false, false, true, true] },
          { label: "Contas de aplicativos da equipe", cells: [false, false, true, true] },
        ],
      },
      {
        title: "Segurança e administração",
        rows: [
          { label: "Funções administrativas", cells: [true, true, true, true] },
          { label: "SSO via SAML e provisionamento via SCIM", cells: [false, false, false, true] },
          { label: "Registro de auditoria", cells: [false, false, false, true] },
          { label: "Retenção e exclusão de dados e lista de IPs permitidos", cells: [false, false, false, true] },
          { label: "Identidade visual e domínio personalizados", cells: [false, false, false, true] },
          { label: "Hospedagem própria", cells: [false, false, false, true] },
        ],
      },
      {
        title: "Cobrança e suporte",
        rows: [
          { label: "Pagamento", cells: ["—", "Cartão", "Cartão", "Fatura e ordem de compra"] },
          { label: "Suporte", cells: ["Comunidade", "E-mail", "E-mail prioritário", "Dedicado"] },
        ],
      },
    ],
  },
  faq: {
    title: "Perguntas frequentes",
    items: [
      {
        question: "Os agentes contam como membros?",
        answer:
          "Não. Você paga pelas pessoas da sua equipe. Agentes, runtimes, squads e skills são ilimitados em todos os planos.",
      },
      {
        question: "O que conta como uma execução de automação?",
        answer:
          "Cada execução que uma automação inicia por agendamento ou gatilho. As execuções que você inicia por conta própria, ao atribuir uma tarefa, conversar no Chat ou mencionar um agente, ficam fora da contagem. O limite é compartilhado por todo o espaço de trabalho. No Pro e no Business, você pode adicionar 1.000 execuções por US$ 10.",
      },
      {
        question: "Quem são os convidados?",
        answer:
          "São pessoas que só precisam acompanhar o trabalho. Elas podem visualizar e comentar nos projetos que você compartilha com elas, sem ocupar vagas. O Business inclui até 50 convidados grátis por espaço de trabalho.",
      },
      {
        question: "O que acontece quando o período de teste termina?",
        answer:
          "Novos espaços de trabalho ganham 14 dias de Business sem cartão de crédito. Nos espaços existentes, você pode iniciar o mesmo teste em Cobrança. Ao fim do teste, escolha um plano ou passe para o Free. Seus dados são preservados e as configurações do Business continuam valendo. Você poderá alterá-las novamente ao fazer upgrade.",
      },
      {
        question: "Como funciona a cobrança por vaga?",
        answer:
          "O Pro e o Business são cobrados por membro. Cada membro ou convite pendente ocupa uma vaga. Convidados e agentes ficam fora da contagem. As vagas adicionadas durante o ciclo são cobradas proporcionalmente. Quando alguém sai, a vaga continua disponível até a renovação, quando só as vagas em uso são cobradas. Não há reembolso durante o ciclo.",
      },
      {
        question: "Posso pedir reembolso?",
        answer:
          "Os planos mensais não são reembolsáveis. Se você cancelar, o plano continua ativo até o fim do período pago. Você pode receber o reembolso integral de um novo plano anual em até 14 dias após a compra. Renovações não são reembolsáveis. Reduções de plano e remoções de vagas não geram reembolso em dinheiro. A redução de plano vira crédito na próxima fatura, e a vaga removida deixa de ser cobrada na próxima renovação. Pacotes de execuções de automações não são reembolsáveis. Se fizermos uma cobrança indevida, o valor será reembolsado integralmente. Para outros casos, escreva para support@multica.ai. Seus direitos previstos na legislação de defesa do consumidor continuam valendo.",
      },
      {
        question: "Como funciona a oferta de lançamento?",
        answer:
          "Assine o Pro ou o Business com cobrança anual até {date} e ganhe 30% de desconto no primeiro ano. As renovações seguem o preço anual normal.",
      },
      {
        question: "Posso hospedar o Multica na minha infraestrutura?",
        answer:
          "Sim. A edição Community é gratuita para uso interno na sua organização. O Enterprise inclui SSO, registro de auditoria, identidade visual personalizada e suporte para hospedagem própria.",
      },
    ],
  },
};
