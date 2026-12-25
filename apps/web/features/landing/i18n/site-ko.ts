import type { LandingDict } from "./types";
import { koDemoCopy } from "./demo-ko";

export const koSiteCopy: Pick<LandingDict, "site" | "home" | "demo" | "meta"> = {
  demo: koDemoCopy,
  meta: {
    home: {
      title: "Multica — 코딩 에이전트를 위한 팀 워크스페이스",
      description:
        "코딩 에이전트를 위한 팀 워크스페이스. Antigravity, Claude Code, Codex 등을 하나의 공유 보드에 연결해 반복적인 개발 작업을 실행하고 모든 결과를 팀이 함께 검토하세요.",
      ogTitle: "Multica — 코딩 에이전트를 위한 팀 워크스페이스",
      ogDescription: "팀과 이미 쓰고 있는 코딩 에이전트를 위한 하나의 공유 보드. 클라우드와 자체 호스팅 모두 지원합니다.",
    },
    about: {
      title: "회사 소개",
      description:
        "Multica(Multiplexed Information and Computing Agent)를 소개합니다. 코딩 에이전트를 위한 소스 공개 팀 워크스페이스입니다.",
      ogTitle: "Multica 소개",
      ogDescription: "Multica를 만든 이야기, 그리고 코딩 에이전트를 위한 팀 워크스페이스를 만드는 이유.",
    },
    changelog: {
      title: "변경 로그",
      description: "Multica의 새로운 소식. 최신 기능, 개선 사항, 수정 사항을 확인하세요.",
      ogTitle: "변경 로그 | Multica",
      ogDescription: "Multica의 최신 업데이트와 릴리스.",
    },
    contactSales: {
      title: "영업팀 문의",
      description: "엔지니어링 팀과 코딩 에이전트를 하나의 워크스페이스에 도입하는 방법을 Multica 팀과 상의하세요.",
      ogTitle: "영업팀 문의 — Multica",
      ogDescription: "팀에 대해 알려 주세요. 영업일 기준 3일 안에 답변드립니다.",
    },
    download: {
      title: "Multica 다운로드",
      description: "macOS, Windows, Linux용 Multica를 다운로드하거나, 서버와 원격 개발 환경에 CLI를 설치하세요.",
      ogTitle: "Multica 다운로드",
      ogDescription: "데몬이 포함된 Multica 데스크톱 앱을 받거나, 서버와 원격 개발 환경에 CLI를 설치하세요.",
    },
    licensing: {
      title: "라이선스",
      description: "Multica를 무료로 쓸 수 있는 경우와 상용 라이선스가 필요한 경우를 흔한 사례로 설명합니다.",
      ogTitle: "라이선스 — Multica",
      ogDescription: "조직 내부에서 자체 호스팅하는 것은 무료입니다. Multica를 다른 사람에게 호스팅 서비스로 제공하려면 상용 라이선스가 필요합니다.",
    },
    pricing: {
      title: "요금",
      description: "작은 팀은 무료, Pro와 Business는 멤버당 요금, Scale은 멤버 무제한 고정 요금, Enterprise는 보안과 셀프 호스팅을 위한 요금제입니다. 에이전트는 모든 요금제에서 무제한입니다.",
      ogTitle: "요금 — Multica",
      ogDescription: "팀원 수만큼만 내고, 에이전트는 마음껏 쓰세요.",
    },
    privacy: {
      title: "개인정보 처리방침",
      description: "Multica가 multica.ai와 Multica Cloud에서 개인정보를 수집, 이용, 보호하는 방법.",
      ogTitle: "개인정보 처리방침 — Multica",
      ogDescription: "Multica가 개인정보를 수집, 이용, 보호하는 방법.",
    },
    terms: {
      title: "이용약관",
      description: "multica.ai에서 호스팅되는 Multica 서비스 이용에 적용되는 약관.",
      ogTitle: "이용약관 — Multica",
      ogDescription: "호스팅되는 Multica 서비스 이용에 적용되는 약관.",
    },
  },
  site: {
    nav: {
      product: "제품",
      solutions: "솔루션",
      resources: "리소스",
      customers: "고객 사례",
      pricing: "요금제",
      documentation: "문서",
      changelog: "변경 로그",
      useCases: "사용 사례",
      blog: "블로그",
      download: "다운로드",
      company: "회사",
      about: "회사 소개",
      careers: "채용",
      press: "보도 자료·브랜드",
      contactSales: "영업팀 문의",
      trust: "신뢰",
      security: "보안",
      licensing: "라이선스",
      privacy: "개인정보 처리방침",
      terms: "이용약관",
    },
    header: {
      home: "Multica 홈",
      navigation: "기본 탐색",
      docs: "문서",
      menu: "메뉴",
      githubStars: "GitHub, 스타 {count}개",
      logIn: "로그인",
      getStarted: "시작하기",
      dashboard: "대시보드",
    },
    footer: {
      tagline: "코딩 에이전트를 위한 팀 워크스페이스.",
      navigation: "푸터",
      language: "언어",
      copyright: "© {year} Multica. All rights reserved.",
      starTurns: "모두 함께 이 별을 {count}바퀴 돌렸어요",
    },
    localeSuggestion: {
      message: "Multica를 한국어로 볼 수 있어요.",
      action: "한국어로 보기",
      dismiss: "닫기",
    },
    cta: {
      title: "오늘 첫 에이전트에게 일을 맡겨 보세요",
      lead: "이미 쓰고 있는 에이전트를 연결하고, 첫 Issue를 맡겨 보세요.",
      getStarted: "시작하기",
      bookDemo: "데모 예약",
    },
  },
  home: {
    hero: {
      headline: "코딩 에이전트를 위한 팀 워크스페이스.",
      lead: "Antigravity, Claude Code, Codex 등을 하나의 공유 보드에 연결하세요. 버그 수정, PR 리뷰, 정기 점검을 백그라운드에서 실행하고 모든 결과를 팀이 직접 검토합니다.",
      download: "다운로드",
      downloadFor: "{os}용 다운로드",
      alsoFor: "다른 버전: {platforms}",
      bookDemo: "데모 예약",
      workflowGroup: "워크플로",
      workflows: {
        ship: {
          label: "기능 출시",
          short: "출시",
          description:
            "워크플로로 움직이는 Multica 프로젝트 보드. Issue가 기획, 개발, 코드 리뷰, 승인, 출시됨 순으로 진행되며 기획 에이전트, 코딩 에이전트, 리뷰 에이전트, 팀원에게 차례로 넘어갑니다",
        },
        triage: {
          label: "버그 분류 및 수정",
          short: "버그 수정",
          description:
            "워크플로로 움직이는 버그 분류 보드. 오토파일럿이 제보를 접수에 등록하고, Issue가 재현, 수정, 답변, 해결됨 순으로 진행되며 분류 에이전트, QA 에이전트, 코딩 에이전트에게 차례로 넘어갑니다",
        },
        checks: {
          label: "야간 정기 점검",
          short: "정기 점검",
          description:
            "오토파일럿으로 움직이는 정기 점검 보드. 밤사이 감지된 문제가 조사, 수정, 리뷰, 병합됨 순으로 진행되며 아침에 팀원이 PR을 승인합니다",
        },
      },
    },
    logoWall: { title: "이런 기업과 대학의 사람들이 Multica를 사용합니다" },
    features: {
      title: "코딩 에이전트로 개발하는 팀을 위해",
      items: {
        runtimes: {
          title: "팀의 모든 컴퓨터와 서버에서 실행",
          body: "명령어 하나로 노트북이나 팀 서버를 연결하면 Antigravity, Claude Code, Codex 등을 자동으로 찾습니다. 관리형 클라우드 샌드박스도 곧 출시됩니다.",
          alt: "런타임 페이지. 팀 머신 두 대와 각각에서 찾은 코딩 도구, 출시 예정인 Multica Cloud가 표시되어 있다",
        },
        workflows: {
          title: "워크플로가 단계마다 일을 넘겨줍니다",
          body: "상태마다 담당자를 정해 두세요. Issue를 다음 단계로 옮기면 그 단계의 에이전트나 팀원에게 넘어갑니다.",
          alt: "‘기능 출시’ 워크플로. 기획은 Lead Agent, 개발은 Backend Agent, 코드 리뷰는 QA Agent, 승인은 Mia Chen에게 넘어가고 마지막은 출시됨. 개발 단계의 인계 설정이 열려 있다",
        },
        chat: {
          title: "채팅에서 에이전트를 멘션하세요",
          body: "Slack, Lark, DingTalk, WeCom, WeChat, Telegram에서. 에이전트가 스레드를 읽고, Issue를 만들고, 작업을 시작합니다.",
          alt: "팀 채팅 채널. Mia가 내보내기 실패 건으로 Backend Agent를 멘션하고, 에이전트가 직접 만들어 처리 중인 Multica 태스크 링크와 함께 답한다",
        },
        autopilots: {
          title: "오토파일럿이 백그라운드에서 정기 점검 실행",
          body: "오류 분류, 불안정한 테스트 수정, 의존성 업데이트가 노트북을 닫아 둔 밤사이에도 일정대로 실행되어 아침에 바로 리뷰할 수 있습니다.",
          alt: "오토파일럿 목록. 예약된 작업 다섯 개와 각 작업의 에이전트, 다음 실행 시각",
        },
        skills: {
          title: "팀 전체가 함께 쓰는 스킬",
          body: "팀의 일하는 방식을 한 번만 적어 두면, 모든 에이전트가 그대로 따릅니다.",
          alt: "스킬 목록. 팀이 작성한 스킬 다섯 개와 각 스킬을 쓰는 에이전트",
        },
      },
    },
    agents: {
      lead: "새로운 에이전트를 배울 필요는 없습니다.",
      title: "이미 쓰고 있는 그대로.",
      all: "에이전트 31종 전체",
    },
    updates: {
      eyebrow: "변경 로그",
      title: "최근 출시.",
      latest: "최신",
      more: "외 {count}건",
      all: "모든 릴리스",
    },
  },
};
