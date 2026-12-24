import type { LandingDict } from "./types";
import { enDemoCopy } from "./demo-en";

export const enSiteCopy: Pick<LandingDict, "site" | "home" | "demo" | "meta"> = {
  demo: enDemoCopy,
  meta: {
    home: {
      title: "Multica — The Team Workspace for Coding Agents",
      description:
        "The team workspace for coding agents. Connect Antigravity, Claude Code, Codex, and more to one shared board — run recurring engineering work and review every result.",
      ogTitle: "Multica — The Team Workspace for Coding Agents",
      ogDescription: "One shared board for your team and the coding agents you already use. Self-hostable or cloud.",
    },
    about: {
      title: "About",
      description:
        "Learn about Multica — multiplexed information and computing agent. A source-available team workspace for coding agents.",
      ogTitle: "About Multica",
      ogDescription: "The story behind Multica and why we're building the team workspace for coding agents.",
    },
    changelog: {
      title: "Changelog",
      description: "See what's new in Multica — latest features, improvements, and fixes.",
      ogTitle: "Changelog | Multica",
      ogDescription: "Latest updates and releases from Multica.",
    },
    contactSales: {
      title: "Contact Sales",
      description: "Talk to the Multica team about bringing your engineering team and coding agents onto one workspace.",
      ogTitle: "Contact Sales — Multica",
      ogDescription: "Tell us about your team. We’ll respond within three business days.",
    },
    download: {
      title: "Download Multica",
      description: "Download Multica for macOS, Windows, or Linux — or install the CLI for servers and remote dev boxes.",
      ogTitle: "Download Multica",
      ogDescription: "Get the Multica desktop app with a bundled daemon, or install the CLI for servers and remote dev boxes.",
    },
    licensing: {
      title: "Licensing",
      description:
        "When you can use Multica for free and when you need a commercial license, explained with common scenarios.",
      ogTitle: "Licensing — Multica",
      ogDescription:
        "Free to self-host inside your organization. Offering Multica to others as a hosted service needs a commercial license.",
    },
    pricing: {
      title: "Pricing",
      description: "Free for small teams, Pro and Business per member, Scale flat-rate for unlimited members, and Enterprise for security and self-hosting. Agents are unlimited on every plan.",
      ogTitle: "Pricing — Multica",
      ogDescription: "Pay for your team. Run as many agents as you like.",
    },
    privacy: {
      title: "Privacy Policy",
      description: "How Multica collects, uses, and protects personal information on multica.ai and Multica Cloud.",
      ogTitle: "Privacy Policy — Multica",
      ogDescription: "How Multica collects, uses, and protects personal information.",
    },
    terms: {
      title: "Terms of Service",
      description: "The terms that govern your use of the hosted Multica service at multica.ai.",
      ogTitle: "Terms of Service — Multica",
      ogDescription: "The terms for using the hosted Multica service.",
    },
  },
  site: {
    nav: {
      product: "Product",
      solutions: "Solutions",
      resources: "Resources",
      customers: "Customers",
      pricing: "Pricing",
      documentation: "Documentation",
      changelog: "Changelog",
      useCases: "Use cases",
      blog: "Blog",
      download: "Download",
      company: "Company",
      about: "About",
      careers: "Careers",
      press: "Press & brand",
      contactSales: "Contact sales",
      trust: "Trust",
      security: "Security",
      licensing: "Licensing",
      privacy: "Privacy",
      terms: "Terms",
    },
    header: {
      home: "Multica home",
      navigation: "Primary",
      docs: "Docs",
      menu: "Menu",
      githubStars: "GitHub, {count} stars",
      logIn: "Sign in",
      getStarted: "Get started",
      dashboard: "Dashboard",
    },
    footer: {
      tagline: "The team workspace for coding agents.",
      navigation: "Footer",
      language: "Language",
      copyright: "© {year} Multica. All rights reserved.",
      starTurns: "Everyone has blown the star round {count} times",
    },
    localeSuggestion: {
      message: "Multica is available in English.",
      action: "View in English",
      dismiss: "Dismiss",
    },
    cta: {
      title: "Put your first agent to work today",
      lead: "Connect the agents you already use and give one its first issue.",
      getStarted: "Get started",
      bookDemo: "Book a demo",
    },
  },
  home: {
    hero: {
      headline: "The team workspace for your coding agents.",
      lead: "Connect Antigravity, Claude Code, Codex, and more to one shared board. Run bug fixes, PR reviews, and scheduled checks in the background — your team reviews every result.",
      download: "Download",
      downloadFor: "Download for {os}",
      alsoFor: "Also for {platforms}",
      bookDemo: "Book a demo",
      workflowGroup: "Workflow",
      workflows: {
        ship: {
          label: "Ship a feature",
          short: "Ship",
          description:
            "A Multica project board run by a workflow: an issue moves from Spec to Build, Code review, Approve and Shipped, handed to a planning agent, a coding agent, a review agent and a teammate in turn",
        },
        triage: {
          label: "Triage & fix bugs",
          short: "Triage",
          description:
            "A Multica project board for bug triage run by a workflow: an autopilot files reports into Inbox, and the issue moves to Reproduce, Fix, Reply and Resolved, handed to a triage agent, a QA agent and a coding agent in turn",
        },
        checks: {
          label: "Nightly checks",
          short: "Checks",
          description:
            "A Multica project board for scheduled engineering checks: an autopilot files overnight failures into Scheduled, and the issue moves through Investigate, Fix, Review and Merged with a human approving the pull request",
        },
      },
    },
    logoWall: { title: "Used by people at these companies and universities" },
    features: {
      title: "Built for engineering teams running coding agents",
      items: {
        runtimes: {
          title: "Runs on every machine your team brings",
          body: "Connect a laptop or team server with one command — Multica auto-detects Antigravity, Claude Code, Codex, and more. Managed cloud sandboxes are coming soon.",
          alt: "The Runtimes page listing two team machines with the coding tools found on each, plus Multica Cloud marked coming soon",
        },
        workflows: {
          title: "Workflows hand off every step",
          body: "Give every status an owner. Moving an issue to the next step hands it to that step’s agent or teammate.",
          alt: "The Ship a feature workflow: Spec handed to Lead Agent, Build to Backend Agent, Code review to QA Agent, Approve to Mia Chen, then Shipped, with the Build step's handoff settings open",
        },
        chat: {
          title: "Mention an agent in chat",
          body: "From Slack, Lark, DingTalk, WeCom, Telegram, or WeChat. The agent reads the thread, files the issue, and gets to work.",
          alt: "A team chat channel where Mia mentions Backend Agent about failing exports, and the agent replies in the channel with a link to the Multica issue it filed and is working on",
        },
        autopilots: {
          title: "Autopilots run recurring checks in the background",
          body: "Sentry triage, flaky tests, and dependency upgrades run on a schedule while laptops are closed — ready for your team to review.",
          alt: "The Autopilots list: five scheduled jobs, each with its agent and its next run",
        },
        skills: {
          title: "Skills the whole team shares",
          body: "Write down how your team does a thing once, and every agent follows it.",
          alt: "The Skills list: five skills the team wrote, each with the agents that use it",
        },
      },
    },
    agents: {
      lead: "No new agent to learn.",
      title: "Bring the ones you already use.",
      all: "All 31 agents",
    },
    updates: {
      eyebrow: "Changelog",
      title: "Recently shipped.",
      latest: "Latest",
      more: "+{count} more",
      all: "All releases",
    },
  },
};
