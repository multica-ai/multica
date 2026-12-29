import type { PricingDict } from "./types";

export const koPricingCopy: PricingDict = {
  eyebrow: "요금",
  title: "팀원 수만큼만 내고, 에이전트는 마음껏 쓰세요.",
  launchOffer: { badge: "출시 혜택", text: "{date}까지 연간 결제 시 첫해 30% 할인" },
  billing: { label: "결제 주기", yearly: "연간", monthly: "월간", save: "20% 절약" },
  teamSize: {
    label: "팀 규모",
    inputLabel: "팀원 수",
    decrease: "팀원 수 줄이기",
    increase: "팀원 수 늘리기",
    membersUnit: "명",
    totalCadence: "/ 월 ({count}명 합계)",
    unitBreakdown: "멤버당 {unit} · {note}",
    overFreeLimit: "Free는 최대 2명까지 지원합니다",
    scaleCheaperHint: "{count}명 팀은 멤버 무제한 Scale이 Business보다 더 저렴합니다.",
  },
  recommended: "추천",
  included: "포함",
  notIncluded: "미포함",
  yearlyNote: "월간 결제 시 {price}",
  monthlyNote: "연간 결제 시 월 {price}",
  firstYear: "첫해 월 {price}",
  plans: {
    free: {
      name: "Free",
      audience: "개인이나 소규모 팀으로 무료 시작. 카드 등록 불필요.",
      cadence: "평생 무료",
      cta: "무료로 시작하기",
      ctaNote: "카드 등록 필요 없음",
      includes: "포함 항목",
      features: [
        { label: "멤버 최대 2명" },
        { label: "에이전트, 런타임, 스쿼드, 스킬 무제한" },
        { label: "태스크, 프로젝트, 실행 기록 무제한" },
        { label: "오토파일럿 실행 월 200회" },
        { label: "앱 호출 월 100회" },
        { label: "1 GB 파일 저장 공간" },
        { label: "사용량 대시보드 30일" },
      ],
    },
    pro: {
      name: "Pro",
      audience: "매일 배포하는 팀을 위해 제한을 없앴습니다.",
      cadence: "멤버당 / 월",
      cta: "시작하기",
      ctaNote: "언제든 해지 가능",
      includes: "포함 항목",
      features: [
        { label: "멤버 무제한" },
        { label: "에이전트, 런타임, 스쿼드, 스킬 무제한" },
        { label: "태스크, 프로젝트, 실행 기록 무제한" },
        { label: "오토파일럿 실행 멤버당 월 1,000회" },
        { label: "앱 호출 멤버당 월 500회" },
        { label: "멤버당 10 GB 저장 공간" },
        { label: "사용량 대시보드 90일" },
      ],
    },
    business: {
      name: "Business",
      audience: "팀이 커져도 누가 무엇을 보고 쓰는지 관리하세요.",
      cadence: "멤버당 / 월",
      cta: "14일 무료 체험",
      ctaNote: "카드 등록 필요 없음 ·",
      ctaNoteLink: "영업팀과 상담",
      includes: "Pro의 모든 기능, 그리고",
      features: [
        { label: "비공개 프로젝트" },
        { label: "무료 게스트 최대 50명" },
        { label: "특정 멤버에게 에이전트, 런타임, 스킬 공유" },
        { label: "팀 앱 계정" },
        { label: "댓글 비밀 정보 스캔" },
        { label: "우선 이메일 지원" },
        { label: "오토파일럿 실행 멤버당 월 3,000회" },
        { label: "앱 호출 멤버당 월 1,500회" },
        { label: "멤버당 100 GB 저장 공간" },
        { label: "사용량 대시보드 365일" },
      ],
    },
    scale: {
      name: "Scale",
      audience: "인원을 세지 않는 Business, 전사 도입용 고정 요금.",
      cadence: "/ 월 · 멤버 무제한",
      cta: "시작하기",
      ctaNote: "언제든 해지 가능",
      includes: "Business의 모든 기능, 그리고",
      features: [
        { label: "멤버 무제한 (좌석당 과금 없음)" },
        { label: "무료 게스트 최대 50명" },
        { label: "오토파일럿 실행 월 50,000회 (공유)" },
        { label: "앱 호출 월 25,000회 (공유)" },
        { label: "2 TB 저장 공간 (공유)" },
        { label: "사용량 대시보드 365일" },
      ],
    },
  },
  enterprise: {
    name: "Enterprise",
    title: "SAML SSO, 감사 로그, 셀프 호스팅이 필요하신가요?",
    badge: "Enterprise · 연간 계약",
    body: "SAML SSO와 SCIM, 감사 로그, 데이터 보존·삭제 정책, IP 허용 목록, 맞춤 브랜딩 및 도메인, 셀프 호스팅 배포, 전담 지원을 제공합니다.",
    cta: "영업팀에 문의",
  },
  selfHost: {
    title: "Multica를 직접 호스팅하시나요?",
    body: "커뮤니티 에디션은 조직 내부에서 무료로 쓸 수 있습니다. Enterprise는 SSO, 감사 로그, 맞춤 브랜딩, 셀프 호스팅 배포 지원을 더합니다.",
    contactSales: "영업팀에 문의",
    licensing: "라이선스",
  },
  compare: {
    title: "요금제 비교",
    lead: "에이전트는 모든 요금제에서 무제한입니다. Pro는 제한을 없애고, Business는 관리 기능을 더하며, Scale은 전사 고정 요금으로 Business 전체를 제공합니다.",
    groups: [
      {
        title: "팀",
        rows: [
          { label: "멤버", cells: ["최대 2명", "무제한", "무제한", "무제한 (고정 요금)", "무제한"] },
          { label: "게스트", hint: "보기와 댓글만, 무료, 좌석 미사용", cells: [false, false, "최대 50명", "최대 50명", "맞춤 견적"] },
          { label: "태스크, 프로젝트, 실행 기록", cells: ["무제한", "무제한", "무제한", "무제한", "무제한"] },
          { label: "파일 저장 공간", cells: ["1 GB", "멤버당 10 GB", "멤버당 100 GB", "2 TB (공유)", "맞춤 견적"] },
        ],
      },
      {
        title: "에이전트와 자동화",
        rows: [
          { label: "에이전트, 런타임, 스쿼드, 스킬", cells: ["무제한", "무제한", "무제한", "무제한", "무제한"] },
          { label: "직접 시작한 실행", cells: ["무제한", "무제한", "무제한", "무제한", "무제한"] },
          {
            label: "오토파일럿 실행",
            hint: "워크스페이스 안에서 공유",
            cells: ["월 200회", "멤버당 월 1,000회", "멤버당 월 3,000회", "월 50,000회", "맞춤 견적"],
          },
          { label: "오토파일럿 추가 실행", cells: [false, "1,000회당 $10", "1,000회당 $10", "1,000회당 $10", "맞춤 견적"] },
          {
            label: "앱 호출",
            hint: "연결된 앱에서 에이전트가 하는 호출",
            cells: ["월 100회", "멤버당 월 500회", "멤버당 월 1,500회", "월 25,000회", "맞춤 견적"],
          },
        ],
      },
      {
        title: "분석",
        rows: [
          { label: "사용량 대시보드 기간", cells: ["30일", "90일", "365일", "365일", "맞춤 견적"] },
        ],
      },
      {
        title: "접근 권한과 관리",
        rows: [
          { label: "비공개 프로젝트", cells: [false, false, true, true, true] },
          { label: "특정 멤버에게 에이전트 공유", cells: [false, false, true, true, true] },
          { label: "특정 멤버에게 런타임 공유", cells: [false, false, true, true, true] },
          { label: "스킬 열람을 특정 멤버로 제한", cells: [false, false, true, true, true] },
          { label: "팀 앱 계정", cells: [false, false, true, true, true] },
        ],
      },
      {
        title: "보안과 관리자",
        rows: [
          { label: "관리자 역할", cells: [true, true, true, true, true] },
          {
            label: "댓글 비밀 정보 스캔",
            hint: "댓글에 붙여 넣은 키와 토큰을 감지해 알리거나 가림",
            cells: [false, false, true, true, true],
          },
          { label: "SAML SSO와 SCIM", cells: [false, false, false, false, true] },
          { label: "감사 로그", cells: [false, false, false, false, true] },
          { label: "데이터 보존·삭제와 IP 허용 목록", cells: [false, false, false, false, true] },
          { label: "맞춤 브랜딩과 도메인", cells: [false, false, false, false, true] },
          { label: "셀프 호스팅 배포", cells: [false, false, false, false, true] },
        ],
      },
      {
        title: "결제와 지원",
        rows: [
          { label: "결제 방법", cells: ["—", "카드", "카드", "카드", "청구서와 구매 주문서"] },
          { label: "지원", cells: ["커뮤니티", "이메일", "우선 이메일", "우선 이메일", "전담 지원"] },
        ],
      },
    ],
  },
  faq: {
    title: "자주 묻는 질문",
    items: [
      {
        question: "에이전트도 멤버로 계산되나요?",
        answer: "아니요. Pro와 Business는 팀원 수만큼 결제하고, Scale은 워크스페이스 전체 고정 요금입니다. 에이전트, 런타임, 스쿼드, 스킬은 모든 요금제에서 무제한입니다.",
      },
      {
        question: "Business 대신 Scale을 선택해야 하는 시점은?",
        answer:
          "Scale은 Business와 동일한 전체 기능을 멤버 수 제한 없는 고정 요금(연간 $299/월, 월간 $375/월)과 워크스페이스 공유 고정 한도(월 50,000회 오토파일럿, 2 TB 스토리지, 월 25,000회 앱 호출)로 제공합니다. 팀원이 13명 이상이면 Scale이 Business보다 저렴합니다.",
      },
      {
        question: "오토파일럿 실행은 무엇을 말하나요?",
        answer:
          "오토파일럿이 일정이나 트리거로 시작하는 실행 한 번 한 번입니다. 태스크 배정, 채팅, 에이전트 멘션처럼 직접 시작한 실행은 집계하지 않습니다. 실행 횟수는 워크스페이스 안에서 공유되며, Pro·Business·Scale에서는 1,000회를 $10에 추가할 수 있습니다.",
      },
      {
        question: "게스트는 누구인가요?",
        answer:
          "진행 상황만 따라가면 되는 사람입니다. 게스트는 공유받은 프로젝트를 보고 댓글을 달 수 있으며, 좌석을 쓰지 않습니다. Business와 Scale에서는 워크스페이스당 최대 50명까지 무료로 초대할 수 있습니다.",
      },
      {
        question: "체험이 끝나면 어떻게 되나요?",
        answer:
          "한 사람당 한 번, 카드 등록 없이 Business를 14일 동안 체험할 수 있습니다. 처음 만든 워크스페이스에서 자동으로 시작되고, 아직 체험한 적이 없는 이전 워크스페이스는 '결제 및 요금제'에서 시작할 수 있습니다. 체험 중 앱 호출과 저장 공간에는 전용 제공량이 있으며 '결제 및 요금제'에서 볼 수 있습니다. 체험이 끝나면 요금제를 고르거나 Free로 전환합니다. 데이터는 삭제되지 않고, 이미 설정한 Business 기능은 그대로 유지되며 업그레이드 후 다시 바꿀 수 있습니다. 댓글 비밀 정보 스캔은 업그레이드할 때까지 일시 중지됩니다.",
      },
      {
        question: "좌석은 어떻게 청구되나요?",
        answer:
          "Pro와 Business는 멤버 단위로 결제합니다. 멤버와 수락 대기 중인 초대는 각각 좌석 1개를 쓰고, 게스트와 에이전트는 쓰지 않습니다. 기간 중간에 추가한 좌석은 일할 계산되며, 멤버가 나가도 다음 갱신까지 계속 쓸 수 있고 갱신 시 사용 중인 좌석만 청구됩니다. Scale은 워크스페이스 고정 요금으로 좌석을 세지 않으며, Scale에서 Business나 Pro로 전환하면 현재 멤버와 대기 중인 초대 기준으로 좌석당 요금이 다시 적용됩니다.",
      },
      {
        question: "환불받을 수 있나요?",
        answer:
          "월간 결제는 환불되지 않습니다. 해지해도 결제한 기간이 끝날 때까지 요금제를 쓸 수 있습니다. 연간 결제를 새로 구매했다면 구매 후 14일 이내에 전액 환불받을 수 있으며, 갱신 결제는 환불되지 않습니다. 다운그레이드와 좌석 축소는 환불되지 않습니다. 다운그레이드해도 결제한 기간이 끝날 때까지 현재 요금제를 쓸 수 있고 다음 갱신부터 새 요금제로 청구되며, 줄인 좌석은 다음 갱신부터 청구되지 않습니다. 오토파일럿 추가 실행은 환불되지 않습니다. 저희가 잘못 청구한 금액은 전액 환불합니다. 그 밖의 문의는 support@multica.ai로 이메일을 보내 주세요. 이 정책은 소비자 보호법에 따른 고객의 권리를 제한하지 않습니다.",
      },
      {
        question: "출시 혜택은 어떻게 받나요?",
        answer: "{date}까지 Pro, Business 또는 Scale을 연간 결제로 구독하면 첫해 30% 할인됩니다. 갱신은 정상 연간 요금으로 진행됩니다.",
      },
      {
        question: "Multica를 직접 호스팅할 수 있나요?",
        answer:
          "네. 커뮤니티 에디션은 조직 내부에서 무료로 쓸 수 있습니다. Enterprise는 SSO, 감사 로그, 맞춤 브랜딩, 셀프 호스팅 배포 지원을 더합니다.",
      },
    ],
  },
};
