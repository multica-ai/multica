import type { PricingDict } from "./types";

export const zhPricingCopy: PricingDict = {
  eyebrow: "定价",
  title: "按团队成员付费，智能体随便用。",
  launchOffer: { badge: "发布优惠", text: "{date}前订阅年付，首年 7 折" },
  billing: { label: "付费周期", yearly: "年付", monthly: "月付", save: "省 20%" },
  teamSize: {
    label: "团队人数",
    inputLabel: "团队成员人数",
    decrease: "减少团队人数",
    increase: "增加团队人数",
    membersUnit: "人",
    totalCadence: "每月（{count} 人总价）",
    unitBreakdown: "每人 {unit} · {note}",
    overFreeLimit: "Free 最多支持 2 位成员",
    scaleCheaperHint: "{count} 人的团队选 Scale 比 Business 更便宜，而且不数人头。",
  },
  recommended: "推荐",
  included: "包含",
  notIncluded: "不包含",
  yearlyNote: "按月付费 {price}",
  monthlyNote: "按年付费每月 {price}",
  firstYear: "首年每月 {price}",
  plans: {
    free: {
      name: "Free",
      audience: "个人或 2 人小团队起步，无需绑卡。",
      cadence: "永久免费",
      cta: "免费开始",
      ctaNote: "无需绑卡",
      includes: "包含",
      features: [
        { label: "最多 2 位成员" },
        { label: "智能体、运行时、小队和 skill 不限数量" },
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
      includes: "包含",
      features: [
        { label: "成员不限" },
        { label: "智能体、运行时、小队和 skill 不限数量" },
        { label: "任务、项目和运行记录不限" },
        { label: "每人每月 1,000 次自动化运行" },
        { label: "每人每月 500 次应用调用" },
        { label: "每人 10 GB 存储" },
        { label: "统计看板最近 90 天" },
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
        { label: "最多 50 位免费访客" },
        { label: "按成员控制智能体、运行时和 skill 的访问权限" },
        { label: "团队应用账号" },
        { label: "评论敏感信息扫描" },
        { label: "优先邮件支持" },
        { label: "每人每月 3,000 次自动化运行" },
        { label: "每人每月 1,500 次应用调用" },
        { label: "每人 100 GB 存储" },
        { label: "统计看板最近 365 天" },
      ],
    },
    scale: {
      name: "Scale",
      audience: "不数人头的 Business，给全公司用。",
      cadence: "每月 · 不数人头",
      cta: "开始使用",
      ctaNote: "随时可以取消",
      includes: "Business 的全部功能，以及",
      features: [
        { label: "成员不限，不数人头" },
        { label: "最多 50 位免费访客" },
        { label: "每月 50,000 次自动化运行（全员共享）" },
        { label: "每月 25,000 次应用调用（全员共享）" },
        { label: "2 TB 存储（全员共享）" },
        { label: "统计看板最近 365 天" },
      ],
    },
  },
  enterprise: {
    name: "Enterprise",
    title: "需要 SAML、审计日志、私有化？",
    badge: "Enterprise · 按年签约",
    body: "提供 SAML 单点登录与 SCIM、审计日志、数据保留与删除策略、IP 白名单、自定义品牌和域名、私有化部署及专属支持。",
    cta: "联系销售",
  },
  selfHost: {
    title: "想自己部署 Multica？",
    body: "社区版在你的组织内部使用是免费的。Enterprise 额外提供单点登录、审计日志、自定义品牌和私有化部署支持。",
    contactSales: "联系销售",
    licensing: "许可协议",
  },
  compare: {
    title: "套餐对比",
    lead: "所有套餐的智能体都不限数量。Pro 去掉限制，Business 增加权限和管理，Scale 让全公司不数人头用上 Business。",
    groups: [
      {
        title: "团队",
        rows: [
          { label: "成员", cells: ["最多 2 位", "不限", "不限", "不限（不数人头）", "不限"] },
          { label: "访客", hint: "可查看和评论，免费，不占席位", cells: [false, false, "最多 50 位", "最多 50 位", "定制"] },
          { label: "任务、项目和运行记录", cells: ["不限", "不限", "不限", "不限", "不限"] },
          { label: "文件存储", cells: ["1 GB", "每人 10 GB", "每人 100 GB", "2 TB（全员共享）", "定制"] },
        ],
      },
      {
        title: "智能体和自动化",
        rows: [
          { label: "智能体、运行时、小队和 skill", cells: ["不限", "不限", "不限", "不限", "不限"] },
          { label: "你自己发起的运行", cells: ["不限", "不限", "不限", "不限", "不限"] },
          {
            label: "自动化运行",
            hint: "在工作区内共享",
            cells: ["每月 200 次", "每人每月 1,000 次", "每人每月 3,000 次", "每月 50,000 次", "定制"],
          },
          { label: "加购自动化运行", cells: [false, "$10 / 1,000 次", "$10 / 1,000 次", "$10 / 1,000 次", "定制"] },
          {
            label: "应用调用",
            hint: "智能体在已连接应用中的调用",
            cells: ["每月 100 次", "每人每月 500 次", "每人每月 1,500 次", "每月 25,000 次", "定制"],
          },
        ],
      },
      {
        title: "统计",
        rows: [
          { label: "统计看板查看范围", cells: ["30 天", "90 天", "365 天", "365 天", "定制"] },
        ],
      },
      {
        title: "权限和管理",
        rows: [
          { label: "私有项目", cells: [false, false, true, true, true] },
          { label: "指定成员使用智能体", cells: [false, false, true, true, true] },
          { label: "运行时共享给指定成员", cells: [false, false, true, true, true] },
          { label: "指定成员查看 skill", cells: [false, false, true, true, true] },
          { label: "团队应用账号", cells: [false, false, true, true, true] },
        ],
      },
      {
        title: "安全和管理员",
        rows: [
          { label: "管理员角色", cells: [true, true, true, true, true] },
          { label: "评论敏感信息扫描", hint: "发现评论中粘贴的密钥和令牌，提醒或自动脱敏", cells: [false, false, true, true, true] },
          { label: "SAML 单点登录和 SCIM", cells: [false, false, false, false, true] },
          { label: "审计日志", cells: [false, false, false, false, true] },
          { label: "数据保留、删除和 IP 白名单", cells: [false, false, false, false, true] },
          { label: "自定义品牌和域名", cells: [false, false, false, false, true] },
          { label: "私有化部署", cells: [false, false, false, false, true] },
        ],
      },
      {
        title: "付款和支持",
        rows: [
          { label: "付款方式", cells: ["—", "银行卡", "银行卡", "银行卡", "对公转账和采购单"] },
          { label: "支持", cells: ["社区", "邮件", "优先邮件", "优先邮件", "专属支持"] },
        ],
      },
    ],
  },
  faq: {
    title: "常见问题",
    items: [
      {
        question: "智能体算成员吗？",
        answer: "不算。Pro 和 Business 按团队里的人付费，Scale 全工作区一口价。所有套餐的智能体、运行时、小队和 skill 都不限数量。",
      },
      {
        question: "什么时候选 Scale 而不是 Business？",
        answer:
          "Scale 包含 Business 的全部功能，不数人头、按固定价格计费（年付 $299/月，月付 $375/月），并提供全工作区共享的固定额度（每月 50,000 次自动化、2 TB 存储、25,000 次应用调用）。团队达到 13 人及以上时，Scale 比 Business 更便宜。",
      },
      {
        question: "什么算一次自动化运行？",
        answer:
          "自动化按计划或触发条件发起的每一次运行。你自己发起的运行，比如分派任务、聊天或 @ 智能体，从不计数。运行次数在工作区内共享，Pro、Business 和 Scale 都可以按 $10 / 1,000 次加购。",
      },
      {
        question: "访客是谁？",
        answer: "只需要跟进进度的人。访客可以查看和评论分享给他们的项目，不占席位。Business 和 Scale 每个工作区最多可免费添加 50 位访客。",
      },
      {
        question: "试用结束后会怎样？",
        answer:
          "每个人可以免费试用一次 Business，共 14 天，不需要绑卡：你创建的第一个工作区会自动开始试用，之前没试用过的老工作区也可以在「账单与套餐」页开启。试用期间的应用调用次数和存储空间有单独的额度，可以在「账单与套餐」页查看。试用结束后，你可以选择一个套餐，或者切换到 Free。数据不会被删除，已经设置好的 Business 功能继续生效，升级后可以再修改。评论敏感信息扫描会暂停，升级后恢复。",
      },
      {
        question: "席位怎么计费？",
        answer:
          "Pro 和 Business 按成员计费：成员和待接受的邀请各占一个席位，访客和智能体不占。周期中途加的席位按剩余天数折算；有人离开后，该席位在续费前仍可给别人用，续费时只按实际占用的席位收费。Scale 采用固定总价、不数人头；若从 Scale 切回 Business 或 Pro，会按当前成员数和待接受邀请数重新按席位计费。",
      },
      {
        question: "可以退款吗？",
        answer:
          "月付不退款；取消后，套餐会用到已付周期结束。首次购买年付后 14 天内可以申请全额退款，续费不退。降级和减少席位不退款：降级后，原套餐会用到已付周期结束，下次续费按新套餐收费；减掉的席位从下次续费起不再收费。自动化加购包不退。如果是我们扣错了款，会全额退还。其他情况请发邮件到 support@multica.ai。以上内容不影响你依法享有的消费者权利。",
      },
      {
        question: "发布优惠怎么用？",
        answer: "在{date}前订阅 Pro、Business 或 Scale 年付，首年 7 折。续费按正常的年付价格。",
      },
      {
        question: "可以自己部署 Multica 吗？",
        answer:
          "可以。社区版在你的组织内部使用是免费的。Enterprise 额外提供单点登录、审计日志、自定义品牌，以及私有化部署的支持。",
      },
    ],
  },
};
