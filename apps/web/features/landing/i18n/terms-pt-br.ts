import type { DocumentBlocks, DocumentSection } from "./types";

/** Brazilian Portuguese translation of the English Terms of Service. */
export const PT_BR_TERMS: {
  title: string;
  meta: string;
  intro: DocumentBlocks;
  sections: DocumentSection[];
} = {
  title: "Termos de serviço",
  meta: "Data de vigência: 9 de dezembro de 2026 · Última atualização: 9 de dezembro de 2026",
  intro: {
    paragraphs: [
      "Estes Termos de serviço (\"Termos\") constituem um contrato entre a Index Labs (Hong Kong) Limited (\"Multica\", \"nós\", \"nos\") e a pessoa ou organização que os aceita (\"Cliente\", \"você\"). Eles regem seu uso do serviço hospedado do Multica em multica.ai (o \"Serviço\"). O Serviço inclui:",
    ],
    bullets: [
      "o aplicativo web;",
      "os aplicativos Desktop e Mobile, a interface de linha de comando e o Daemon do Multica, quando usados com o serviço hospedado; e",
      "as APIs relacionadas.",
    ],
    closing: [
      "Se você aceitar estes Termos em nome de uma empresa ou outra organização, confirma que tem poderes para vinculá-la a estes Termos, e \"você\" passa a se referir a essa organização.",
      "Implantações em infraestrutura própria. Estes Termos não se aplicam se você executar o software do Multica em sua própria infraestrutura. Esse uso é regido pela licença que acompanha o software (incluindo a licença “Multica License” — Apache License 2.0 sujeita a condições adicionais — e quaisquer termos de licença específicos que regem diretórios ou componentes empresariais e que também incorporam essas condições adicionais). Você é o único responsável por essa implantação.",
    ],
  },
  sections: [
    {
      heading: "1. Definições",
      bullets: [
        "Espaço de trabalho: área de uma conta no Serviço em que são organizados os membros, os agentes e o conteúdo.",
        "Proprietário e administrador: funções do espaço de trabalho com autoridade para gerenciar membros, funções, cobranças e configurações.",
        "Conteúdo do cliente: tudo o que você ou seus usuários enviam para um espaço de trabalho ou criam nele, incluindo tarefas, comentários, documentos, mensagens do Chat, configurações de agentes, Skills, anexos e resultados.",
        "Credenciais armazenadas: segredos que você armazena no Serviço para que seus agentes ou integrações possam usá-los. Incluem variáveis de ambiente dos agentes, argumentos dos agentes, configurações de servidores MCP e credenciais ou autorizações das integrações que você conecta.",
        "Runtime: máquina ou ambiente que você controla ou escolhe. Ele executa o Daemon do Multica, recebe tarefas do Serviço e executa agentes.",
        "Ações dos agentes: tudo o que um agente faz durante a execução no seu Runtime ou por meio das suas integrações. Isso inclui gerar ou modificar código, executar comandos, enviar alterações para repositórios, fazer chamadas a serviços externos e publicar comentários ou mensagens.",
        "Resultados: conteúdo gerado por agentes ou recursos de IA.",
        "Serviços de terceiros: serviços que não são fornecidos pelo Multica, incluindo provedores de modelos de IA, hospedagem de código, plataformas de mensagens e servidores MCP.",
      ],
    },
    {
      heading: "2. Uso do Serviço",
      subsections: [
        {
          heading: "2.1 Uso empresarial e profissional",
          paragraphs: [
            "O Serviço é fornecido para uso empresarial e profissional. Ao aceitar estes Termos, você confirma que usa o Serviço para essas finalidades.",
          ],
        },
        {
          heading: "2.2 Elegibilidade",
          paragraphs: [
            "Você deve ter pelo menos 18 anos e capacidade jurídica para celebrar um contrato vinculante.",
          ],
        },
        {
          heading: "2.3 Governança do espaço de trabalho",
          paragraphs: [
            "Os proprietários e administradores são responsáveis por:",
          ],
          bullets: [
            "gerenciar quem faz parte do espaço de trabalho e qual é a função de cada membro;",
            "gerenciar os links de convite; e",
            "decidir quais agentes cada membro pode acionar.",
          ],
          closing: [
            "Um agente acionado por um membro pode usar credenciais armazenadas configuradas por outro membro, e cabe ao espaço de trabalho gerenciar esse risco internamente. Os controles de permissão do Serviço são projetados para funcionar conforme descrito em nossa documentação. O proprietário é responsável por garantir que os usuários do espaço de trabalho cumpram estes Termos.",
          ],
        },
        {
          heading: "2.4 Uso aceitável",
          paragraphs: [
            "Você não poderá realizar nenhuma das ações a seguir nem permitir que qualquer pessoa que use sua conta ou seu espaço de trabalho as realize:",
          ],
          bullets: [
            "usar o Serviço em violação à legislação aplicável ou aos direitos de terceiros, ou para armazenar ou distribuir conteúdo ilícito;",
            "atacar ou prejudicar o funcionamento do Serviço ou de qualquer outro sistema, rede ou conta, inclusive por meio dos agentes que você executa;",
            "burlar limites de uso, mecanismos de cobrança, controles de acesso ou medidas de segurança; ou",
            "revender o Serviço ou usar o software do Multica para fornecer um serviço hospedado a terceiros, salvo conforme permitido pela licença que acompanha esse software.",
          ],
        },
        {
          heading: "2.5 Licença de uso do Serviço e propriedade intelectual",
          bullets: [
            "Nossos direitos. O Multica e seus licenciantes detêm todos os direitos, títulos e interesses relativos ao Serviço, incluindo seu software, suas interfaces, sua documentação, suas marcas, seus logotipos e outros bens de propriedade intelectual. Todos os direitos não concedidos expressamente nestes Termos ficam reservados.",
            "Seu direito de usar o Serviço. Desde que você cumpra estes Termos, concedemos a você um direito limitado, não exclusivo, intransferível e revogável de acessar e usar o Serviço para suas finalidades empresariais ou profissionais internas durante a vigência destes Termos.",
            "Conteúdo do cliente e software de código aberto. A titularidade do conteúdo do cliente é regida pela seção 4.1. Qualquer uso do código-fonte do Multica ou de distribuições hospedadas em infraestrutura própria fora do Serviço hospedado é regido exclusivamente pela licença que acompanha esse código (como a licença “Multica License” ou a licença aplicável ao componente empresarial), e estes Termos não alteram essas licenças nem concedem quaisquer direitos sobre marcas.",
          ],
        },
        {
          heading: "2.6 Recursos em prévia e em versão beta",
          paragraphs: [
            "Podemos disponibilizar determinados recursos ou serviços como \"Prévia\", \"Beta\", \"Experimental\", \"Acesso antecipado\" ou \"Em breve\" (como futuras ofertas de computação hospedada ou de créditos). Os recursos em prévia são fornecidos exclusivamente para avaliação, podem ser alterados, limitados ou descontinuados a qualquer momento sem aviso prévio, podem não estar cobertos pelos compromissos padrão de suporte ou disponibilidade e são fornecidos \"no estado em que se encontram\", sem compromisso de disponibilizá-los ao público em geral.",
          ],
        },
      ],
    },
    {
      heading: "3. Suas responsabilidades",
      subsections: [
        {
          heading: "3.1 Credenciais da conta e credenciais locais",
          paragraphs: [
            "Você é responsável por:",
          ],
          bullets: [
            "manter em sigilo suas credenciais de acesso, seus tokens de acesso pessoal e seus tokens do Daemon; e",
            "garantir a segurança dos dispositivos que os armazenam.",
          ],
          closing: [
            "Você é responsável por todas as atividades realizadas em sua conta e em seu espaço de trabalho, exceto aquelas causadas por terceiros que explorem uma vulnerabilidade no próprio Serviço. Você deve revogar prontamente qualquer credencial que acredite ter sido comprometida e nos avisar pelo e-mail [support@multica.ai](mailto:support@multica.ai).",
          ],
        },
        {
          heading: "3.2 Credenciais armazenadas",
          paragraphs: [
            "Você decide quais credenciais armazenar no Serviço e quais permissões elas concedem. Você é responsável por:",
          ],
          bullets: [
            "(a) usar credenciais com as permissões mínimas necessárias para seus agentes;",
            "(b) definir limites de uso e de gastos junto ao provedor emissor, quando essa opção estiver disponível;",
            "(c) fazer a rotação periódica das credenciais; e",
            "(d) revogar uma credencial na origem se suspeitar de uso indevido.",
          ],
          closing: [
            "Você é responsável pelas ações que seus agentes e integrações realizam com suas credenciais armazenadas.",
          ],
        },
        {
          heading: "3.3 Runtimes e ações dos agentes",
          paragraphs: [
            "Os Runtimes são executados em ambientes que você controla ou escolhe, e os agentes usam suas próprias contas nos provedores de modelos de IA. Você é responsável por:",
          ],
          bullets: [
            "garantir a segurança dos seus Runtimes;",
            "pagar as taxas cobradas pelos seus provedores de modelos; e",
            "analisar os resultados e as ações dos agentes, bem como suas consequências.",
          ],
          closing: [
            "Os agentes podem cometer erros ou agir de maneiras que você não pretendia. Você não deve confiar nos resultados nem nas ações dos agentes sem uma análise adequada.",
          ],
        },
        {
          heading: "3.4 Serviços de terceiros",
          paragraphs: [
            "Seu uso dos serviços de terceiros é regido pelos termos desses próprios serviços. Não nos responsabilizamos pela disponibilidade, conduta, segurança ou cobranças desses serviços.",
          ],
        },
        {
          heading: "3.5 Conteúdo do cliente",
          paragraphs: [
            "Você é responsável pela licitude do conteúdo do cliente e por ter os direitos necessários para enviá-lo ao Serviço.",
          ],
        },
      ],
    },
    {
      heading: "4. Conteúdo do cliente e dados",
      subsections: [
        {
          heading: "4.1 Titularidade",
          paragraphs: [
            "Na relação entre você e nós, a titularidade do conteúdo do cliente é sua. Você nos concede uma licença limitada para hospedar, processar, transmitir e exibir o conteúdo do cliente, apenas na medida necessária para fornecer o Serviço, garantir sua segurança e prestar suporte, bem como para cumprir exigências legais.",
          ],
        },
        {
          heading: "4.2 Não utilização para treinamento",
          paragraphs: [
            "Não usamos o conteúdo do cliente para treinar modelos de IA nem para fazer o ajuste fino desses modelos.",
          ],
          bullets: [
            "Alguns recursos do Serviço enviam conteúdo do cliente a um provedor de modelos que contratamos, por exemplo, para sugerir títulos de conversas no Chat e prompts de acompanhamento. Exigimos que esse provedor não use esse conteúdo para treinamento e o identificamos em nossa Política de privacidade.",
            "Esse compromisso não abrange as contas nos provedores de modelos que seus agentes usam no seu Runtime. Essas contas são regidas pelos contratos que você celebrou com esses provedores.",
          ],
        },
        {
          heading: "4.3 Funções na proteção de dados",
          bullets: [
            "Em relação aos dados pessoais presentes no conteúdo do cliente, você é o controlador, nós somos seu operador e tratamos esses dados exclusivamente para fornecer o Serviço e de acordo com suas instruções. Se precisar de um contrato de tratamento de dados, entre em contato pelo e-mail [support@multica.ai](mailto:support@multica.ai).",
            "Em relação aos dados da conta, de cobrança e de uso do Serviço, atuamos como controlador independente nos termos da nossa Política de privacidade ([multica.ai/privacy](https://multica.ai/privacy)).",
          ],
        },
        {
          heading: "4.4 Exclusão",
          subsections: [
            {
              heading: "Exclusão do espaço de trabalho",
              paragraphs: [
                "Um proprietário pode excluir um espaço de trabalho nas configurações desse espaço após cancelar qualquer assinatura paga ativa com renovação automática vinculada a ele. Quando um espaço de trabalho é excluído, o conteúdo do cliente desse espaço é excluído imediatamente do nosso banco de dados principal, e os arquivos anexos são eliminados do armazenamento de arquivos prontamente, em até 7 dias.",
              ],
            },
            {
              heading: "Exclusão da conta",
              paragraphs: [
                "Você pode excluir sua conta em Configurações → Perfil no aplicativo web ou Desktop (após a verificação do e-mail) ou entrar em contato conosco pelo e-mail [support@multica.ai](mailto:support@multica.ai) se precisar de ajuda. A exclusão da conta tem efeito imediato e não pode ser desfeita.",
              ],
              bullets: [
                "Pré-requisitos: antes de excluir sua conta, você deve transferir a propriedade de qualquer espaço de trabalho que tenha outros membros e do qual você seja o único proprietário ou excluir esse espaço de trabalho. Você também deve cancelar qualquer assinatura paga com renovação automática que você pague ou que pertença a um espaço de trabalho que será excluído junto com sua conta.",
                "Escopo: a exclusão da sua conta remove seus dados pessoais da conta, suas credenciais e seus chats privados (imediatamente ou por meio de processos em segundo plano logo depois) e exclui todos os espaços de trabalho dos quais você seja o único membro. Você deixa de fazer parte dos demais espaços de trabalho aos quais pertencia. O conteúdo com que você contribuiu nesses espaços de trabalho (como tarefas, comentários e documentos) pertence a eles (consulte a Seção 4.3) e permanece lá sem seus dados pessoais, exceto quando seu nome aparece no próprio conteúdo.",
                "Retenção limitada: podemos conservar uma quantidade limitada de informações quando exigido por lei, para fins de registro de cobrança e registro fiscal, para resolver disputas ou para prevenir fraudes e abusos.",
              ],
            },
            {
              heading: "Dados dos Runtimes",
              paragraphs: [
                "Os dados armazenados nos seus Runtimes, como diretórios de trabalho, cópias de repositórios e transcrições de execuções, estão sob seu controle e não são excluídos por nós.",
              ],
            },
          ],
        },
      ],
    },
    {
      heading: "5. Segurança",
      subsections: [
        {
          heading: "5.1 Programa de segurança",
          paragraphs: [
            "Mantemos medidas técnicas e organizacionais razoáveis destinadas a proteger o Conteúdo do Cliente contra acesso não autorizado, perda ou divulgação. Não reduziremos de forma significativa o nível geral de segurança do Serviço durante a vigência destes Termos. Podemos descrever essas medidas com mais detalhes em nosso site.",
          ],
        },
        {
          heading: "5.2 Credenciais armazenadas",
          paragraphs: [
            "Criptografamos as Credenciais Armazenadas sob nossa guarda no nível da aplicação, além da criptografia no nível do armazenamento. Só as descriptografamos quando necessário para:",
          ],
          bullets: [
            "enviá-las ao seu Runtime;",
            "operar uma integração que você configurou; ou",
            "exibi-las a um usuário autorizado do seu espaço de trabalho que solicite visualizá-las.",
          ],
          closing: [
            "Algumas integrações são conectadas por meio de um provedor de integrações terceirizado que detém a própria autorização. Esse provedor está listado em nossa Política de Privacidade.",
          ],
        },
        {
          heading: "5.3 Acesso pela equipe",
          paragraphs: [
            "Nossa equipe acessa o Conteúdo do Cliente somente quando necessário para:",
          ],
          bullets: [
            "operar e manter o Serviço e solucionar problemas relacionados a ele;",
            "prestar o suporte que você solicitar;",
            "investigar ou responder a incidentes de segurança ou abusos; ou",
            "cumprir a legislação.",
          ],
          closing: [
            "O acesso é restrito aos integrantes da equipe que precisam dele para essas finalidades.",
          ],
        },
        {
          heading: "5.4 Notificação de incidentes de segurança",
          paragraphs: [
            "Se confirmarmos um incidente de segurança que afete os dados do seu espaço de trabalho, notificaremos o proprietário desse espaço de trabalho em até 72 horas após a confirmação. Sempre que possível, também notificaremos os membros que configuraram as Credenciais Armazenadas afetadas.",
          ],
          bullets: [
            "Conteúdo da notificação: na medida do que se souber até aquele momento, a natureza do incidente, os dados afetados, as medidas que tomamos e as providências que recomendamos que você tome.",
            "Atualizações: manteremos você a par de novas informações relevantes à medida que estiverem disponíveis.",
            "Ausência de admissão de culpa: a notificação não constitui reconhecimento de culpa ou responsabilidade.",
            "Exclusão: esta Seção não se aplica a incidentes causados por você ou por seus usuários.",
          ],
        },
        {
          heading: "5.5 Medidas emergenciais",
          paragraphs: [
            "Para proteger você, outros clientes ou o Serviço, podemos tomar medidas razoáveis sem aviso prévio, inclusive:",
          ],
          bullets: [
            "suspender contas, espaços de trabalho ou Runtimes;",
            "invalidar sessões, tokens de acesso pessoal, tokens do Daemon, URLs de Webhook e links de convite; e",
            "desativar recursos temporariamente.",
          ],
          closing: [
            "Limitaremos o alcance e a duração dessas medidas ao mínimo razoavelmente possível e notificaremos os clientes afetados posteriormente. Não nos responsabilizamos por interrupções decorrentes de medidas tomadas de boa-fé nos termos desta Seção.",
          ],
        },
        {
          heading: "5.6 Revogação de credenciais expostas",
          paragraphs: [
            "Se tivermos motivos razoáveis para acreditar que uma Credencial Armazenada possa ter sido exposta, poderemos, sem obrigação de fazê-lo, enviá-la ao emissor ou usar o mecanismo de revogação do emissor para que ela possa ser revogada. Você nos autoriza a fazer isso.",
          ],
          bullets: [
            "Notificaremos você quando fizermos isso.",
            "Não nos responsabilizamos por quaisquer interrupções no funcionamento dos seus sistemas ou serviços decorrentes da revogação, inclusive em outros sistemas que usem a mesma credencial.",
          ],
        },
      ],
    },
    {
      heading: "6. Exclusão de garantias",
      paragraphs: [
        "Exceto conforme expressamente previsto nestes Termos, o Serviço, os Resultados e as Ações dos Agentes são fornecidos \"no estado em que se encontram\" e \"conforme disponíveis\". Excluímos todas as demais garantias, expressas ou implícitas, inclusive as de comercialização, adequação a uma finalidade específica e não violação de direitos. Não garantimos que o Serviço funcionará sem interrupções ou erros, nem que os Resultados serão precisos.",
      ],
    },
    {
      heading: "7. Limitação de responsabilidade",
      subsections: [
        {
          heading: "7.1 Perdas excluídas",
          paragraphs: [
            "Nenhuma das partes se responsabiliza por:",
          ],
          bullets: [
            "perdas indiretas, incidentais, especiais ou consequenciais;",
            "perda de lucros, receita, valor de fundo de comércio ou dados; ou",
            "custos de serviços substitutos.",
          ],
          closing: [
            "Também não nos responsabilizamos por cobranças em que você incorra ao usar Serviços de Terceiros, inclusive cobranças pelo uso por meio das suas Credenciais Armazenadas.",
          ],
          subsections: [
            {
              heading: "Exceção em caso de violação da Seção 5 por nossa parte",
              paragraphs: [
                "Na medida em que decorram de uma violação da Seção 5 por nossa parte, os itens a seguir não estão excluídos por esta Seção 7.1 e permanecem sujeitos à Seção 7.2:",
              ],
              bullets: [
                "(a) cobranças pelo uso de Serviços de Terceiros por meio das suas Credenciais Armazenadas; e",
                "(b) custos diretos razoáveis em que você efetivamente incorra para responder à violação, como os de rotação de credenciais.",
              ],
              closing: [
                "Todas as demais perdas listadas nesta Seção 7.1 permanecem excluídas.",
              ],
            },
          ],
        },
        {
          heading: "7.2 Limite máximo",
          paragraphs: [
            "A responsabilidade total acumulada de cada parte decorrente destes Termos ou relacionada a eles, consideradas todas as reivindicações em conjunto, não excederá o maior dos seguintes valores:",
          ],
          bullets: [
            "(a) os valores pagos ou devidos por você a nós pelo Serviço nos 12 meses anteriores ao primeiro evento que der origem à responsabilidade; e",
            "(b) US$100.",
          ],
        },
        {
          heading: "7.3 Exceções",
          paragraphs: [
            "As Seções 7.1 e 7.2 não se aplicam a:",
          ],
          bullets: [
            "(a) negligência grave, conduta dolosa ou fraude de qualquer das partes;",
            "(b) suas obrigações de pagamento ou suas obrigações nos termos da Seção 8; ou",
            "(c) qualquer responsabilidade que não possa ser limitada ou excluída de acordo com a legislação aplicável.",
          ],
        },
        {
          heading: "7.4 Direitos irrenunciáveis",
          paragraphs: [
            "Nenhuma disposição destes Termos limita ou exclui qualquer responsabilidade ou direito seu que, de acordo com a legislação aplicável, não possa ser limitado ou excluído.",
          ],
        },
        {
          heading: "7.5 Ausência de efeito retroativo",
          paragraphs: [
            "Estes Termos se aplicam somente a eventos ocorridos após a data em que passarem a vincular você pela primeira vez. Eles não afetam nenhum direito, reivindicação ou medida de reparação referente a eventos anteriores, que continuam regidos pelos termos e pela legislação aplicáveis à época.",
          ],
        },
      ],
    },
    {
      heading: "8. Indenização",
      paragraphs: [
        "Você deverá nos defender e nos indenizar em caso de reivindicações de terceiros decorrentes de:",
      ],
      bullets: [
        "violação da Seção 2.4 ou da Seção 3.5 por você; ou",
        "seu Conteúdo do Cliente.",
      ],
    },
    {
      heading: "9. Tarifas",
      paragraphs: [
        "Se você adquirir um plano pago ou um complemento, concordará em pagar as tarifas e aceitará as condições de cobrança e reembolso apresentadas em nossa página de preços e na finalização da compra. Essas condições fazem parte destes Termos.",
      ],
    },
    {
      heading: "10. Suspensão e rescisão",
      subsections: [
        {
          heading: "10.1 Por você",
          paragraphs: [
            "Você pode deixar de usar o Serviço a qualquer momento.",
          ],
          bullets: [
            "Os proprietários podem excluir um espaço de trabalho nas configurações desse espaço após cancelar todas as assinaturas pagas ativas com renovação automática vinculadas a ele (consulte a Seção 4.4).",
            "Você pode excluir sua conta em Configurações → Perfil no aplicativo web ou Desktop, desde que cumpra os pré-requisitos da Seção 4.4.",
          ],
        },
        {
          heading: "10.2 Por nós",
          paragraphs: [
            "Podemos suspender ou encerrar seu acesso:",
          ],
          bullets: [
            "se você cometer uma violação substancial destes Termos;",
            "se o uso que você fizer do Serviço representar um risco à segurança; ou",
            "conforme exigido por lei.",
          ],
          closing: [
            "Sempre que for razoavelmente possível, primeiro notificaremos você e lhe daremos a oportunidade de corrigir o problema. A Seção 5.5 se aplica às medidas emergenciais.",
          ],
        },
        {
          heading: "10.3 Exportação",
          paragraphs: [
            "A exclusão de um espaço de trabalho tem efeito imediato. Não há opção de exportação completa do espaço de trabalho. É possível exportar listas de tarefas em formato CSV no aplicativo e, antes de excluir um espaço de trabalho, você pode solicitar uma exportação mais abrangente do Conteúdo do Cliente desse espaço de trabalho pelo e-mail [support@multica.ai](mailto:support@multica.ai). Forneceremos essa exportação sempre que for razoavelmente possível.",
          ],
        },
        {
          heading: "10.4 Disposições que permanecem em vigor",
          paragraphs: [
            "As seguintes disposições permanecem em vigor após a rescisão:",
          ],
          bullets: [
            "Seção 2.5 (quanto à titularidade do Serviço e da propriedade intelectual);",
            "Seção 3, quanto às atividades anteriores à rescisão;",
            "Seção 4.4;",
            "a última frase da Seção 5.5;",
            "Seções 6, 7 e 8;",
            "Seção 9, quanto às tarifas acumuladas antes da rescisão; e",
            "Seção 12.",
          ],
        },
      ],
    },
    {
      heading: "11. Alterações nestes Termos",
      subsections: [
        {
          heading: "11.1 Aviso de alterações substanciais",
          paragraphs: [
            "Avisaremos sobre alterações substanciais com pelo menos 30 dias de antecedência, por e-mail aos titulares das contas ou por meio do Serviço. A continuidade do uso após a data de entrada em vigor constitui aceitação das alterações.",
          ],
        },
        {
          heading: "11.2 Alterações para assinaturas pagas",
          paragraphs: [
            "Se uma alteração entrar em vigor durante a vigência de uma assinatura paga e você discordar dela, poderá rescindir o contrato. Reembolsaremos os valores pagos antecipadamente referentes ao período restante da assinatura.",
          ],
        },
        {
          heading: "11.3 Primeira versão",
          paragraphs: [
            "Estes Termos se aplicam a novos usuários a partir de 9 de dezembro de 2026. Para usuários atuais, aplicam-se a partir de 8 de janeiro de 2027. A continuidade do uso do Serviço após essa data constitui aceitação destes Termos. Aplica-se a Seção 7.5.",
          ],
        },
      ],
    },
    {
      heading: "12. Disposições gerais",
      subsections: [
        {
          heading: "12.1 Legislação aplicável e foro",
          paragraphs: [
            "Estes Termos são regidos pelas leis da Região Administrativa Especial de Hong Kong. Os tribunais de Hong Kong têm competência exclusiva, sem prejuízo de quaisquer direitos irrenunciáveis de proteção ao consumidor.",
          ],
        },
        {
          heading: "12.2 Força maior",
          paragraphs: [
            "Nenhuma das partes se responsabiliza pelo descumprimento ou pelo atraso no cumprimento de suas obrigações causado por eventos que estejam além de seu controle razoável. Isso não se aplica às obrigações de pagamento.",
          ],
        },
        {
          heading: "12.3 Feedback",
          paragraphs: [
            "Se você nos enviar feedback ou sugestões sobre o Serviço, poderemos usá-los sem restrições ou obrigações perante você.",
          ],
        },
        {
          heading: "12.4 Controles de exportação e sanções",
          paragraphs: [
            "Você cumprirá as leis aplicáveis de controle de exportações e sanções. Você não usará o Serviço em nenhum país sujeito a sanções nem em benefício de qualquer país ou pessoa sujeito a sanções.",
          ],
        },
        {
          heading: "12.5 Outras disposições",
          bullets: [
            "Integralidade do acordo e prevalência: estes Termos, a Política de Privacidade e qualquer formulário de pedido aplicável constituem a totalidade do acordo entre nós sobre as matérias de que tratam. Em caso de conflito entre estes Termos e um acordo assinado em separado ou um formulário de pedido, o acordo ou formulário prevalecerá na medida do conflito.",
            "Independência das disposições: se alguma disposição for inexequível, as demais permanecerão em vigor.",
            "Cessão: podemos ceder estes Termos em decorrência de uma fusão, aquisição ou venda de ativos.",
            "Notificações: as notificações são enviadas ao endereço de e-mail associado à sua conta ou ao proprietário do espaço de trabalho.",
            "Idioma: em caso de tradução destes Termos, prevalecerá a versão em inglês.",
          ],
        },
      ],
    },
    {
      heading: "Contato",
      paragraphs: [
        "Index Labs (Hong Kong) Limited, [support@multica.ai](mailto:support@multica.ai).",
      ],
    },
  ],
};
