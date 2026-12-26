import type { PricingDict } from "./types";

export const enPricingCopy: PricingDict = {
  eyebrow: "Pricing",
  title: "Pay for your team. Run as many agents as you like.",
  launchOffer: { badge: "Launch offer", text: "30% off your first year on annual plans, until {date}" },
  billing: { label: "Billing period", yearly: "Yearly", monthly: "Monthly", save: "Save 20%" },
  teamSize: {
    label: "Team size",
    inputLabel: "Number of team members",
    decrease: "Decrease team size",
    increase: "Increase team size",
    membersUnit: "members",
    totalCadence: "/ month · {count} members",
    unitBreakdown: "{unit} / member · {note}",
    overFreeLimit: "Free supports up to 2 members",
    scaleCheaperHint: "For {count} members, Scale costs less than Business with unlimited seats.",
  },
  recommended: "Recommended",
  included: "Included",
  notIncluded: "Not included",
  yearlyNote: "{price} if billed monthly",
  monthlyNote: "{price} / month if billed yearly",
  firstYear: "{price} / month in your first year",
  plans: {
    free: {
      name: "Free",
      audience: "Start for free with a small team — no credit card required.",
      cadence: "forever",
      cta: "Start for free",
      ctaNote: "No credit card required",
      includes: "Includes",
      features: [
        { label: "Up to 2 members" },
        { label: "Unlimited agents, runtimes, squads, and skills" },
        { label: "Unlimited issues, projects, and run history" },
        { label: "200 autopilot runs / month" },
        { label: "100 app calls / month" },
        { label: "1 GB file storage" },
        { label: "30-day usage dashboard" },
      ],
    },
    pro: {
      name: "Pro",
      audience: "Remove the limits for teams that ship every day.",
      cadence: "per member / month",
      cta: "Get started",
      ctaNote: "Cancel anytime",
      includes: "Includes",
      features: [
        { label: "Unlimited members" },
        { label: "Unlimited agents, runtimes, squads, and skills" },
        { label: "Unlimited issues, projects, and run history" },
        { label: "1,000 autopilot runs / member / month" },
        { label: "500 app calls / member / month" },
        { label: "10 GB storage per member" },
        { label: "90-day usage dashboard" },
      ],
    },
    business: {
      name: "Business",
      audience: "Control who sees and runs what as your team grows.",
      cadence: "per member / month",
      cta: "Start 14-day trial",
      ctaNote: "No credit card ·",
      ctaNoteLink: "Talk to sales",
      includes: "Everything in Pro, plus",
      features: [
        { label: "Private projects" },
        { label: "Up to 50 free guests" },
        { label: "Agent, runtime, and skill access for specific members" },
        { label: "Team app accounts" },
        { label: "Comment secret scanning" },
        { label: "Priority email support" },
        { label: "3,000 autopilot runs / member / month" },
        { label: "1,500 app calls / member / month" },
        { label: "100 GB storage per member" },
        { label: "365-day usage dashboard" },
      ],
    },
    scale: {
      name: "Scale",
      audience: "All of Business for your whole company, without counting seats.",
      cadence: "/ month · Unlimited members",
      cta: "Get started",
      ctaNote: "Cancel anytime",
      includes: "Everything in Business, with",
      features: [
        { label: "Unlimited members — no per-seat billing" },
        { label: "Up to 50 free guests" },
        { label: "50,000 autopilot runs / month (shared)" },
        { label: "25,000 app calls / month (shared)" },
        { label: "2 TB storage (shared)" },
        { label: "365-day usage dashboard" },
      ],
    },
  },
  enterprise: {
    name: "Enterprise",
    title: "Need SAML SSO, audit logs, or self-hosting?",
    badge: "Enterprise · Annual contract",
    body: "Add SAML SSO and SCIM, audit logs, data retention and deletion policies, IP allowlist, custom branding and domain, self-hosted deployment, and dedicated support.",
    cta: "Contact sales",
  },
  selfHost: {
    title: "Self-hosting Multica?",
    body: "The Community edition is free for internal use in your organization. Enterprise adds SSO, audit log, custom branding, and support for your own deployment.",
    contactSales: "Contact sales",
    licensing: "Licensing",
  },
  compare: {
    title: "Compare plans",
    lead: "Agents are unlimited everywhere. Pro removes limits, Business adds control, and Scale gives your whole company Business at a flat price.",
    groups: [
      {
        title: "Team",
        rows: [
          { label: "Members", cells: ["Up to 2", "Unlimited", "Unlimited", "Unlimited (flat price)", "Unlimited"] },
          { label: "Guests", hint: "View and comment, free, no seat", cells: [false, false, "Up to 50", "Up to 50", "Custom"] },
          { label: "Issues, projects, and run history", cells: ["Unlimited", "Unlimited", "Unlimited", "Unlimited", "Unlimited"] },
          { label: "File storage", cells: ["1 GB", "10 GB / member", "100 GB / member", "2 TB (shared)", "Custom"] },
        ],
      },
      {
        title: "Agents and automation",
        rows: [
          { label: "Agents, runtimes, squads, and skills", cells: ["Unlimited", "Unlimited", "Unlimited", "Unlimited", "Unlimited"] },
          { label: "Runs you start yourself", cells: ["Unlimited", "Unlimited", "Unlimited", "Unlimited", "Unlimited"] },
          {
            label: "Autopilot runs",
            hint: "Shared across the workspace",
            cells: ["200 / month", "1,000 / member / mo", "3,000 / member / mo", "50,000 / month", "Custom"],
          },
          { label: "Extra autopilot runs", cells: [false, "$10 per 1,000", "$10 per 1,000", "$10 per 1,000", "Custom"] },
          {
            label: "App calls",
            hint: "Calls agents make in connected apps",
            cells: ["100 / month", "500 / member / mo", "1,500 / member / mo", "25,000 / month", "Custom"],
          },
        ],
      },
      {
        title: "Insights",
        rows: [
          { label: "Usage dashboard history", cells: ["30 days", "90 days", "365 days", "365 days", "Custom"] },
        ],
      },
      {
        title: "Access and control",
        rows: [
          { label: "Private projects", cells: [false, false, true, true, true] },
          { label: "Agent access for specific members", cells: [false, false, true, true, true] },
          { label: "Runtime sharing with specific members", cells: [false, false, true, true, true] },
          { label: "Skill visibility for specific members", cells: [false, false, true, true, true] },
          { label: "Team app accounts", cells: [false, false, true, true, true] },
        ],
      },
      {
        title: "Security and admin",
        rows: [
          { label: "Admin roles", cells: [true, true, true, true, true] },
          {
            label: "Comment secret scanning",
            hint: "Flags or redacts keys and tokens pasted into comments",
            cells: [false, false, true, true, true],
          },
          { label: "SAML SSO and SCIM", cells: [false, false, false, false, true] },
          { label: "Audit log", cells: [false, false, false, false, true] },
          { label: "Data retention, deletion, and IP allowlist", cells: [false, false, false, false, true] },
          { label: "Custom branding and domain", cells: [false, false, false, false, true] },
          { label: "Self-hosted deployment", cells: [false, false, false, false, true] },
        ],
      },
      {
        title: "Billing and support",
        rows: [
          { label: "Payment", cells: ["—", "Card", "Card", "Card", "Invoice and PO"] },
          { label: "Support", cells: ["Community", "Email", "Priority email", "Priority email", "Dedicated"] },
        ],
      },
    ],
  },
  faq: {
    title: "Questions",
    items: [
      {
        question: "Do agents count as members?",
        answer:
          "No. On Pro and Business you pay for the people on your team, and Scale is one flat price for the whole workspace. Agents, runtimes, squads, and skills are unlimited on every plan.",
      },
      {
        question: "When should I choose Scale instead of Business?",
        answer:
          "Scale has the exact same features as Business, with unlimited members at a flat price ($299/month billed yearly, $375/month billed monthly) and fixed workspace-wide quotas (50,000 autopilot runs/month, 2 TB storage, 25,000 app calls/month). At 13 or more members, Scale costs less than Business.",
      },
      {
        question: "What counts as an autopilot run?",
        answer:
          "Each run an autopilot starts on a schedule or trigger. Runs you start yourself, by assigning an issue, chatting, or mentioning an agent, are never counted. Runs are pooled across the workspace, and Pro, Business, and Scale can add 1,000 more for $10.",
      },
      {
        question: "Who are guests?",
        answer:
          "People who only need to follow along. Guests can view and comment on the projects you share with them and don't take a seat. Business and Scale each include up to 50 free guests per workspace.",
      },
      {
        question: "What happens when the trial ends?",
        answer:
          "Each person gets one 14-day Business trial without a credit card: the first workspace you create starts it automatically, and an older workspace that has never had one can start it from Billing. The trial has its own allowance for app calls and storage, shown in Billing. When it ends, you pick a plan or move to Free. Nothing is deleted, and Business settings you already set up keep working; you can change them again after upgrading. Comment secret scanning pauses until you upgrade.",
      },
      {
        question: "How are seats billed?",
        answer:
          "Pro and Business are billed per member: members and pending invitations each take a seat; guests and agents don't. Seats added mid-cycle are prorated, and when someone leaves, their seat stays available until renewal, which then bills only seats in use. Scale is billed at one flat workspace price with no per-seat counting; if you switch from Scale back to Business or Pro, seats are counted from your current members and pending invitations.",
      },
      {
        question: "Can I get a refund?",
        answer:
          "Monthly plans aren't refundable; if you cancel, your plan stays active until the end of the period you paid for. A new annual plan can be refunded in full within 14 days of purchase; renewals can't. Downgrades and removed seats aren't refunded: when you move to a lower plan, you keep your current one until the end of the period you paid for and the next renewal bills the new plan, and a removed seat isn't billed at the next renewal. Autopilot run packs are non-refundable. If we charge you in error, we refund it in full. For anything else, email support@multica.ai. None of this limits your rights under consumer protection law.",
      },
      {
        question: "How does the launch offer work?",
        answer:
          "Subscribe to Pro, Business, or Scale with annual billing by {date} and your first year is 30% off. Renewals are at the regular annual price.",
      },
      {
        question: "Can I self-host Multica?",
        answer:
          "Yes. The Community edition is free for internal use in your organization. Enterprise adds SSO, audit log, custom branding, and support for self-hosted deployments.",
      },
    ],
  },
};
