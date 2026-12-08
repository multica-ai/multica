import type { PricingDict } from "./types";

export const zhPricingCopy: PricingDict = {
  eyebrow: "定价",
  title: "按团队成员付费，智能体随便用。",
  lead: "每个套餐都可以在自己的运行时上使用不限数量的智能体，你自己发起的运行从不计数。Claude Code、Codex 或任何你已经在用的编码智能体都可以接入。",
  launchOffer: { badge: "发布优惠", text: "{date}前订阅年付，首年 7 折" },
  billing: { label: "付费周期", yearly: "年付", monthly: "月付", save: "省 20%" },
  recommended: "推荐",
  soon: "即将推出",
  included: "包含",
  notIncluded: "不包含",
  yearlyNote: "按月付费 {price}",
  monthlyNote: "按年付费每月 {price}",
  firstYear: "首年 {price}",
  plans: {
    free: {
      name: "Free",
      audience: "适合个人和刚起步的小团队。",
      cadence: "永久免费",
      cta: "免费开始",
      ctaNote: "不需要绑卡",
      includes: "包含",
      features: [
        { label: "最多 5 位成员" },
        { label: "智能体、运行时、小队和技能不限数量" },
        { label: "任务、项目和运行记录不限" },
        { label: "每月 200 次自动化运行" },
        { label: "每月 100 次应用调用" },
        { label: "1 GB 文件存储" },
        { label: "统计看板最近 30 天" },
      ],
    },
    pro: {
      name: "Pro",
      audience: "去掉限制，适合每天都在交付的团队。",
      cadence: "每人每月",
      cta: "开始使用",
      ctaNote: "随时可以取消",
      includes: "Free 的全部功能，以及",
      features: [
        { label: "成员不限" },
        { label: "每人最多带 5 位免费访客" },
        { label: "每人每月 1,000 次自动化运行" },
        { label: "每人每月 500 次应用调用" },
        { label: "每人 10 GB 存储" },
        { label: "统计看板最近 90 天" },
        { label: "Multica Cloud 额度", soon: true },
      ],
    },
    business: {
      name: "Business",
      audience: "团队变大后，管好谁能看、谁能用。",
      cadence: "每人每月",
      cta: "免费试用 14 天",
      ctaNote: "不需要绑卡 ·",
      ctaNoteLink: "联系销售",
      includes: "Pro 的全部功能，以及",
      features: [
        { label: "私有项目" },
        { label: "按成员分配智能体和运行时" },
        { label: "团队应用账号" },
        { label: "每人每月 3,000 次自动化运行" },
        { label: "每人每月 1,500 次应用调用" },
        { label: "每人 100 GB 存储" },
        { label: "统计看板最近 365 天" },
      ],
    },
    enterprise: {
      name: "Enterprise",
      audience: "满足安全、合规和私有化部署的需求。",
      cadence: "按年签约",
      cta: "联系销售",
      ctaNote: "Multica Cloud 或私有化部署",
      includes: "Business 的全部功能，以及",
      features: [
        { label: "SAML 单点登录和 SCIM" },
        { label: "审计日志" },
        { label: "数据保留和删除策略" },
        { label: "IP 白名单" },
        { label: "自定义品牌和域名" },
        { label: "私有化部署" },
        { label: "对公转账和专属支持" },
      ],
    },
  },
  customPrice: "定制",
  cloudCredits: {
    title: "Multica Cloud 额度",
    body: "不用自己的电脑，也能在托管的运行时和模型上跑智能体。额度按接近成本的价格计费，在工作区内共享，自托管的实例以后也能购买。",
  },
  selfHost: {
    title: "想自己部署 Multica？",
    body: "社区版在你的组织内部使用是免费的。Enterprise 额外提供单点登录、审计日志、自定义品牌和私有化部署支持。",
    contactSales: "联系销售",
    licensing: "许可协议",
  },
  compare: {
    title: "套餐对比",
    lead: "所有套餐的智能体都不限数量。Pro 去掉限制，Business 增加权限和管理。",
    groups: [
      {
        title: "团队",
        rows: [
          { label: "成员", cells: ["最多 5 位", "不限", "不限", "不限"] },
          { label: "访客", hint: "可查看和评论，免费，不占席位", cells: [false, "每人 5 位", "每人 5 位", "定制"] },
          { label: "任务、项目和运行记录", cells: ["不限", "不限", "不限", "不限"] },
          { label: "文件存储", cells: ["1 GB", "每人 10 GB", "每人 100 GB", "定制"] },
        ],
      },
      {
        title: "智能体和自动化",
        rows: [
          { label: "智能体、运行时、小队和技能", cells: ["不限", "不限", "不限", "不限"] },
          { label: "你自己发起的运行", cells: ["不限", "不限", "不限", "不限"] },
          {
            label: "自动化运行",
            hint: "在工作区内共享",
            cells: ["每月 200 次", "每人每月 1,000 次", "每人每月 3,000 次", "定制"],
          },
          { label: "加购自动化运行", cells: [false, "$10 / 1,000 次", "$10 / 1,000 次", "定制"] },
          {
            label: "应用调用",
            hint: "智能体在已连接应用中的调用",
            cells: ["每月 100 次", "每人每月 500 次", "每人每月 1,500 次", "定制"],
          },
          { label: "Multica Cloud 额度", soon: true, cells: [false, "包含", "包含更多", "定制"] },
        ],
      },
      {
        title: "统计",
        rows: [
          { label: "统计看板查看范围", cells: ["30 天", "90 天", "365 天", "定制"] },
        ],
      },
      {
        title: "权限和管理",
        rows: [
          { label: "私有项目", cells: [false, false, true, true] },
          { label: "指定成员使用智能体", cells: [false, false, true, true] },
          { label: "运行时共享给指定成员", cells: [false, false, true, true] },
          { label: "团队应用账号", cells: [false, false, true, true] },
        ],
      },
      {
        title: "安全和管理员",
        rows: [
          { label: "管理员角色", cells: [true, true, true, true] },
          { label: "SAML 单点登录和 SCIM", cells: [false, false, false, true] },
          { label: "审计日志", cells: [false, false, false, true] },
          { label: "数据保留、删除和 IP 白名单", cells: [false, false, false, true] },
          { label: "自定义品牌和域名", cells: [false, false, false, true] },
          { label: "私有化部署", cells: [false, false, false, true] },
        ],
      },
      {
        title: "付款和支持",
        rows: [
          { label: "付款方式", cells: ["—", "银行卡", "银行卡", "对公转账和采购单"] },
          { label: "支持", cells: ["社区", "邮件", "优先邮件", "专属支持"] },
        ],
      },
    ],
  },
  faq: {
    title: "常见问题",
    items: [
      {
        question: "智能体算成员吗？",
        answer: "不算。你只为团队里的人付费。所有套餐的智能体、运行时、小队和技能都不限数量。",
      },
      {
        question: "什么算一次自动化运行？",
        answer:
          "自动化按计划或触发条件发起的每一次运行。你自己发起的运行，比如分派任务、聊天或 @ 智能体，从不计数。运行次数在工作区内共享，Pro 和 Business 可以按 $10 / 1,000 次加购。",
      },
      {
        question: "访客是谁？",
        answer: "只需要跟进进度的人。访客可以查看和评论分享给他们的项目，不占席位。Pro 和 Business 每个付费成员最多可以带 5 位免费访客。",
      },
      {
        question: "试用结束后会怎样？",
        answer:
          "新工作区可以免费试用 14 天 Business，不需要绑卡；已有的工作区也可以在「账单与套餐」页开始同样的试用。试用结束后，你可以选择一个套餐，或者切换到 Free。数据不会被删除，已经设置好的 Business 功能继续生效，升级后可以再修改。",
      },
      {
        question: "席位怎么计费？",
        answer:
          "Pro 和 Business 按成员计费。成员和待接受的邀请各占一个席位，访客和智能体不占。周期中途加的席位按剩余天数折算。有人离开后，这个席位在续费前仍然可以给别人用，续费时只按实际占用的席位收费。周期中途不退款。",
      },
      {
        question: "可以退款吗？",
        answer:
          "月付不退款；取消后，套餐会用到已付周期结束。首次购买年付后 14 天内可以申请全额退款，续费不退。降级和减少席位不退现金：降级的差价抵扣下期账单，减掉的席位从下次续费起不再收费。自动化加购包不退。如果是我们扣错了款，会全额退还。其他情况请发邮件到 support@multica.ai。以上内容不影响你依法享有的消费者权利。",
      },
      {
        question: "发布优惠怎么用？",
        answer: "在{date}前订阅 Pro 或 Business 年付，首年 7 折。续费按正常的年付价格。",
      },
      {
        question: "可以自己部署 Multica 吗？",
        answer:
          "可以。社区版在你的组织内部使用是免费的。Enterprise 额外提供单点登录、审计日志、自定义品牌，以及私有化部署的支持。",
      },
    ],
  },
};
