import { Menu, type MenuItemConstructorOptions } from "electron";
import type { AppMenuCommand } from "../shared/app-menu";
import type { UpdaterDownloadState } from "../shared/updater-types";
import { resolveDialogLocale, type DialogLocale } from "./dialog-locale";
import { DEV_TOOLBAR_MENU_LABEL } from "./dev-toolbar-toggle";

export interface AppMenuCopy {
  about: (appName: string) => string;
  checkForUpdates: string;
  restartToUpdate: (version: string) => string;
  settings: string;
  services: string;
  hide: (appName: string) => string;
  hideOthers: string;
  showAll: string;
  quit: (appName: string) => string;
  file: string;
  newTab: string;
  reopenClosedTab: string;
  newWorkspaceWindow: string;
  newIssue: string;
  newChat: string;
  closeTab: string;
  closeWindow: string;
  edit: string;
  undo: string;
  redo: string;
  cut: string;
  copy: string;
  paste: string;
  pasteAndMatchStyle: string;
  delete: string;
  selectAll: string;
  view: string;
  commandPalette: string;
  findInPage: string;
  toggleSidebar: string;
  toggleRightSidebar: string;
  toggleQuickChat: string;
  actualSize: string;
  zoomIn: string;
  zoomOut: string;
  toggleFullScreen: string;
  toggleDevTools: string;
  go: string;
  back: string;
  forward: string;
  inbox: string;
  myIssues: string;
  allIssues: string;
  projects: string;
  workflows: string;
  agents: string;
  runtimes: string;
  localDaemonMonitor: string;
  window: string;
  minimize: string;
  zoom: string;
  bringAllToFront: string;
  help: string;
  documentation: string;
  reportIssue: string;
}

const APP_MENU_COPY: Record<DialogLocale, AppMenuCopy> = {
  en: {
    about: (appName) => `About ${appName}`,
    checkForUpdates: "Check for Updates…",
    restartToUpdate: (version) => `Restart to Update (v${version})…`,
    settings: "Settings…",
    services: "Services",
    hide: (appName) => `Hide ${appName}`,
    hideOthers: "Hide Others",
    showAll: "Show All",
    quit: (appName) => `Quit ${appName}`,
    file: "File",
    newTab: "New Tab",
    reopenClosedTab: "Reopen Closed Tab",
    newWorkspaceWindow: "New Workspace Window",
    newIssue: "New Issue",
    newChat: "New Chat",
    closeTab: "Close Tab",
    closeWindow: "Close Window",
    edit: "Edit",
    undo: "Undo",
    redo: "Redo",
    cut: "Cut",
    copy: "Copy",
    paste: "Paste",
    pasteAndMatchStyle: "Paste and Match Style",
    delete: "Delete",
    selectAll: "Select All",
    view: "View",
    commandPalette: "Command Palette…",
    findInPage: "Find…",
    toggleSidebar: "Toggle Sidebar",
    toggleRightSidebar: "Toggle Right Sidebar",
    toggleQuickChat: "Toggle Quick Chat",
    actualSize: "Actual Size",
    zoomIn: "Zoom In",
    zoomOut: "Zoom Out",
    toggleFullScreen: "Toggle Full Screen",
    toggleDevTools: "Toggle Developer Tools",
    go: "Go",
    back: "Back",
    forward: "Forward",
    inbox: "Inbox",
    myIssues: "My Issues",
    allIssues: "All Issues",
    projects: "Projects",
    workflows: "Workflows",
    agents: "Agents",
    runtimes: "Local Runtimes",
    localDaemonMonitor: "Local Daemon Monitor…",
    window: "Window",
    minimize: "Minimize",
    zoom: "Zoom",
    bringAllToFront: "Bring All to Front",
    help: "Help",
    documentation: "Documentation",
    reportIssue: "Report an Issue",
  },
  "zh-Hans": {
    about: (appName) => `关于 ${appName}`,
    checkForUpdates: "检查更新…",
    restartToUpdate: (version) => `重启以安装更新 (v${version})…`,
    settings: "设置…",
    services: "服务",
    hide: (appName) => `隐藏 ${appName}`,
    hideOthers: "隐藏其他",
    showAll: "全部显示",
    quit: (appName) => `退出 ${appName}`,
    file: "文件",
    newTab: "新建标签页",
    reopenClosedTab: "重新打开关闭的标签页",
    newWorkspaceWindow: "新建工作区窗口",
    newIssue: "新建 Issue",
    newChat: "新建对话",
    closeTab: "关闭标签页",
    closeWindow: "关闭窗口",
    edit: "编辑",
    undo: "撤销",
    redo: "重做",
    cut: "剪切",
    copy: "拷贝",
    paste: "粘贴",
    pasteAndMatchStyle: "粘贴并匹配样式",
    delete: "删除",
    selectAll: "全选",
    view: "显示",
    commandPalette: "命令面板…",
    findInPage: "页内查找…",
    toggleSidebar: "切换侧边栏",
    toggleRightSidebar: "切换右侧属性栏",
    toggleQuickChat: "切换快捷对话",
    actualSize: "实际大小",
    zoomIn: "放大",
    zoomOut: "缩小",
    toggleFullScreen: "切换全屏幕",
    toggleDevTools: "开发者工具",
    go: "前往",
    back: "后退",
    forward: "前进",
    inbox: "收件箱",
    myIssues: "我的 Issues",
    allIssues: "所有 Issues",
    projects: "项目",
    workflows: "工作流",
    agents: "智能体",
    runtimes: "本地运行时",
    localDaemonMonitor: "本地 Daemon 监控…",
    window: "窗口",
    minimize: "最小化",
    zoom: "缩放",
    bringAllToFront: "前置全部窗口",
    help: "帮助",
    documentation: "文档",
    reportIssue: "反馈问题",
  },
  "zh-Hant": {
    about: (appName) => `關於 ${appName}`,
    checkForUpdates: "檢查更新…",
    restartToUpdate: (version) => `重新啟動以更新 (v${version})…`,
    settings: "設定…",
    services: "服務",
    hide: (appName) => `隱藏 ${appName}`,
    hideOthers: "隱藏其他",
    showAll: "顯示全部",
    quit: (appName) => `結束 ${appName}`,
    file: "檔案",
    newTab: "新增分頁",
    reopenClosedTab: "重新開啟已關閉的分頁",
    newWorkspaceWindow: "新增工作區視窗",
    newIssue: "新增 Issue",
    newChat: "新增對話",
    closeTab: "關閉分頁",
    closeWindow: "關閉視窗",
    edit: "編輯",
    undo: "還原",
    redo: "重做",
    cut: "剪下",
    copy: "拷貝",
    paste: "貼上",
    pasteAndMatchStyle: "貼上並符合樣式",
    delete: "刪除",
    selectAll: "全選",
    view: "顯示方式",
    commandPalette: "命令面板…",
    findInPage: "頁內尋找…",
    toggleSidebar: "切換側邊欄",
    toggleRightSidebar: "切換右側屬性欄",
    toggleQuickChat: "切換快捷對話",
    actualSize: "實際大小",
    zoomIn: "放大",
    zoomOut: "縮小",
    toggleFullScreen: "切換全螢幕",
    toggleDevTools: "開發者工具",
    go: "前往",
    back: "上一頁",
    forward: "下一頁",
    inbox: "收件匣",
    myIssues: "我的 Issues",
    allIssues: "所有 Issues",
    projects: "專案",
    workflows: "工作流",
    agents: "智能體",
    runtimes: "本機執行環境",
    localDaemonMonitor: "本機 Daemon 監控…",
    window: "視窗",
    minimize: "最小化",
    zoom: "縮放",
    bringAllToFront: "將此程式所有視窗移至最前",
    help: "說明",
    documentation: "文件",
    reportIssue: "回報問題",
  },
  ja: {
    about: (appName) => `${appName} について`,
    checkForUpdates: "アップデートを確認…",
    restartToUpdate: (version) => `再起動してアップデート (v${version})…`,
    settings: "設定…",
    services: "サービス",
    hide: (appName) => `${appName} を隠す`,
    hideOthers: "ほかを隠す",
    showAll: "すべてを表示",
    quit: (appName) => `${appName} を終了`,
    file: "ファイル",
    newTab: "新規タブ",
    reopenClosedTab: "閉じたタブを開き直す",
    newWorkspaceWindow: "新規ワークスペースウィンドウ",
    newIssue: "新規 Issue",
    newChat: "新規チャット",
    closeTab: "タブを閉じる",
    closeWindow: "ウィンドウを閉じる",
    edit: "編集",
    undo: "取り消す",
    redo: "やり直す",
    cut: "カット",
    copy: "コピー",
    paste: "ペースト",
    pasteAndMatchStyle: "ペーストしてスタイルを合わせる",
    delete: "削除",
    selectAll: "すべてを選択",
    view: "表示",
    commandPalette: "コマンドパレット…",
    findInPage: "ページ内検索…",
    toggleSidebar: "サイドバーを切り替え",
    toggleRightSidebar: "右サイドバーを切り替え",
    toggleQuickChat: "クイックチャットを切り替え",
    actualSize: "実際のサイズ",
    zoomIn: "拡大",
    zoomOut: "縮小",
    toggleFullScreen: "フルスクリーンを切り替え",
    toggleDevTools: "開発者ツール",
    go: "移動",
    back: "戻る",
    forward: "進む",
    inbox: "受信トレイ",
    myIssues: "自分の Issues",
    allIssues: "すべての Issues",
    projects: "プロジェクト",
    workflows: "ワークフロー",
    agents: "エージェント",
    runtimes: "ローカルランタイム",
    localDaemonMonitor: "ローカル Daemon モニター…",
    window: "ウィンドウ",
    minimize: "しまう",
    zoom: "拡大/縮小",
    bringAllToFront: "すべてを手前に移動",
    help: "ヘルプ",
    documentation: "ドキュメント",
    reportIssue: "問題を報告",
  },
  ko: {
    about: (appName) => `${appName}에 관하여`,
    checkForUpdates: "업데이트 확인…",
    restartToUpdate: (version) => `재시작하여 업데이트 (v${version})…`,
    settings: "설정…",
    services: "서비스",
    hide: (appName) => `${appName} 가리기`,
    hideOthers: "기타 가리기",
    showAll: "모두 보기",
    quit: (appName) => `${appName} 종료`,
    file: "파일",
    newTab: "새 탭",
    reopenClosedTab: "닫은 탭 다시 열기",
    newWorkspaceWindow: "새 워크스페이스 창",
    newIssue: "새 Issue",
    newChat: "새 채팅",
    closeTab: "탭 닫기",
    closeWindow: "창 닫기",
    edit: "편집",
    undo: "실행 취소",
    redo: "다시 실행",
    cut: "오려두기",
    copy: "복사하기",
    paste: "붙여넣기",
    pasteAndMatchStyle: "붙여넣고 스타일 일치시키기",
    delete: "삭제",
    selectAll: "모두 선택",
    view: "보기",
    commandPalette: "명령 팔레트…",
    findInPage: "페이지에서 찾기…",
    toggleSidebar: "사이드바 전환",
    toggleRightSidebar: "오른쪽 사이드바 전환",
    toggleQuickChat: "빠른 채팅 전환",
    actualSize: "실제 크기",
    zoomIn: "확대",
    zoomOut: "축소",
    toggleFullScreen: "전체 화면 전환",
    toggleDevTools: "개발자 도구",
    go: "이동",
    back: "뒤로",
    forward: "앞으로",
    inbox: "받은편지함",
    myIssues: "내 Issues",
    allIssues: "모든 Issues",
    projects: "프로젝트",
    workflows: "워크플로",
    agents: "에이전트",
    runtimes: "로컬 런타임",
    localDaemonMonitor: "로컬 Daemon 모니터…",
    window: "윈도우",
    minimize: "최소화",
    zoom: "확대/축소",
    bringAllToFront: "모두 앞으로 가져오기",
    help: "도움말",
    documentation: "문서",
    reportIssue: "문제 신고",
  },
  fr: {
    about: (appName) => `À propos de ${appName}`,
    checkForUpdates: "Rechercher les mises à jour…",
    restartToUpdate: (version) => `Redémarrer pour mettre à jour (v${version})…`,
    settings: "Réglages…",
    services: "Services",
    hide: (appName) => `Masquer ${appName}`,
    hideOthers: "Masquer les autres",
    showAll: "Tout afficher",
    quit: (appName) => `Quitter ${appName}`,
    file: "Fichier",
    newTab: "Nouvel onglet",
    reopenClosedTab: "Rouvrir l'onglet fermé",
    newWorkspaceWindow: "Nouvelle fenêtre d'espace",
    newIssue: "Nouvelle issue",
    newChat: "Nouveau chat",
    closeTab: "Fermer l'onglet",
    closeWindow: "Fermer la fenêtre",
    edit: "Édition",
    undo: "Annuler",
    redo: "Rétablir",
    cut: "Couper",
    copy: "Copier",
    paste: "Coller",
    pasteAndMatchStyle: "Coller et adapter le style",
    delete: "Supprimer",
    selectAll: "Tout sélectionner",
    view: "Présentation",
    commandPalette: "Palette de commandes…",
    findInPage: "Rechercher…",
    toggleSidebar: "Afficher/masquer la barre latérale",
    toggleRightSidebar: "Afficher/masquer le panneau droit",
    toggleQuickChat: "Afficher/masquer le chat rapide",
    actualSize: "Taille réelle",
    zoomIn: "Zoom avant",
    zoomOut: "Zoom arrière",
    toggleFullScreen: "Plein écran",
    toggleDevTools: "Outils de développement",
    go: "Aller",
    back: "Précédent",
    forward: "Suivant",
    inbox: "Boîte de réception",
    myIssues: "Mes issues",
    allIssues: "Toutes les issues",
    projects: "Projets",
    workflows: "Workflows",
    agents: "Agents",
    runtimes: "Runtimes locaux",
    localDaemonMonitor: "Moniteur Daemon local…",
    window: "Fenêtre",
    minimize: "Réduire",
    zoom: "Zoom",
    bringAllToFront: "Tout ramener au premier plan",
    help: "Aide",
    documentation: "Documentation",
    reportIssue: "Signaler un problème",
  },
  es: {
    about: (appName) => `Acerca de ${appName}`,
    checkForUpdates: "Buscar actualizaciones…",
    restartToUpdate: (version) => `Reiniciar para actualizar (v${version})…`,
    settings: "Ajustes…",
    services: "Servicios",
    hide: (appName) => `Ocultar ${appName}`,
    hideOthers: "Ocultar otros",
    showAll: "Mostrar todo",
    quit: (appName) => `Salir de ${appName}`,
    file: "Archivo",
    newTab: "Nueva pestaña",
    reopenClosedTab: "Reabrir pestaña cerrada",
    newWorkspaceWindow: "Nueva ventana de espacio",
    newIssue: "Nueva issue",
    newChat: "Nuevo chat",
    closeTab: "Cerrar pestaña",
    closeWindow: "Cerrar ventana",
    edit: "Edición",
    undo: "Deshacer",
    redo: "Rehacer",
    cut: "Cortar",
    copy: "Copiar",
    paste: "Pegar",
    pasteAndMatchStyle: "Pegar con el mismo estilo",
    delete: "Eliminar",
    selectAll: "Seleccionar todo",
    view: "Ver",
    commandPalette: "Paleta de comandos…",
    findInPage: "Buscar…",
    toggleSidebar: "Alternar barra lateral",
    toggleRightSidebar: "Alternar panel derecho",
    toggleQuickChat: "Alternar chat rápido",
    actualSize: "Tamaño real",
    zoomIn: "Acercar",
    zoomOut: "Alejar",
    toggleFullScreen: "Pantalla completa",
    toggleDevTools: "Herramientas de desarrollo",
    go: "Ir",
    back: "Atrás",
    forward: "Adelante",
    inbox: "Bandeja de entrada",
    myIssues: "Mis issues",
    allIssues: "Todas las issues",
    projects: "Proyectos",
    workflows: "Flujos de trabajo",
    agents: "Agentes",
    runtimes: "Entornos locales",
    localDaemonMonitor: "Monitor de Daemon local…",
    window: "Ventana",
    minimize: "Minimizar",
    zoom: "Zoom",
    bringAllToFront: "Traer todo al frente",
    help: "Ayuda",
    documentation: "Documentación",
    reportIssue: "Informar de un problema",
  },
  ru: {
    about: (appName) => `О приложении ${appName}`,
    checkForUpdates: "Проверить обновления…",
    restartToUpdate: (version) => `Перезапустить для обновления (v${version})…`,
    settings: "Настройки…",
    services: "Службы",
    hide: (appName) => `Скрыть ${appName}`,
    hideOthers: "Скрыть остальные",
    showAll: "Показать все",
    quit: (appName) => `Завершить ${appName}`,
    file: "Файл",
    newTab: "Новая вкладка",
    reopenClosedTab: "Открыть закрытую вкладку",
    newWorkspaceWindow: "Новое окно пространства",
    newIssue: "Новая задача",
    newChat: "Новый чат",
    closeTab: "Закрыть вкладку",
    closeWindow: "Закрыть окно",
    edit: "Правка",
    undo: "Отменить",
    redo: "Повторить",
    cut: "Вырезать",
    copy: "Скопировать",
    paste: "Вставить",
    pasteAndMatchStyle: "Вставить без форматирования",
    delete: "Удалить",
    selectAll: "Выделить всё",
    view: "Вид",
    commandPalette: "Палитра команд…",
    findInPage: "Найти на странице…",
    toggleSidebar: "Боковая панель",
    toggleRightSidebar: "Правая панель",
    toggleQuickChat: "Быстрый чат",
    actualSize: "Фактический размер",
    zoomIn: "Увеличить",
    zoomOut: "Уменьшить",
    toggleFullScreen: "Полноэкранный режим",
    toggleDevTools: "Инструменты разработчика",
    go: "Переход",
    back: "Назад",
    forward: "Вперёд",
    inbox: "Входящие",
    myIssues: "Мои задачи",
    allIssues: "Все задачи",
    projects: "Проекты",
    workflows: "Рабочие процессы",
    agents: "Агенты",
    runtimes: "Локальные рантаймы",
    localDaemonMonitor: "Монитор локального Daemon…",
    window: "Окно",
    minimize: "Свернуть",
    zoom: "Масштаб",
    bringAllToFront: "Все окна на передний план",
    help: "Справка",
    documentation: "Документация",
    reportIssue: "Сообщить о проблеме",
  },
  "pt-BR": {
    about: (appName) => `Sobre o ${appName}`,
    checkForUpdates: "Verificar atualizações…",
    restartToUpdate: (version) => `Reiniciar para atualizar (v${version})…`,
    settings: "Configurações…",
    services: "Serviços",
    hide: (appName) => `Ocultar ${appName}`,
    hideOthers: "Ocultar outros",
    showAll: "Mostrar tudo",
    quit: (appName) => `Encerrar ${appName}`,
    file: "Arquivo",
    newTab: "Nova aba",
    reopenClosedTab: "Reabrir aba fechada",
    newWorkspaceWindow: "Nova janela do espaço",
    newIssue: "Nova tarefa",
    newChat: "Novo chat",
    closeTab: "Fechar aba",
    closeWindow: "Fechar janela",
    edit: "Editar",
    undo: "Desfazer",
    redo: "Refazer",
    cut: "Recortar",
    copy: "Copiar",
    paste: "Colar",
    pasteAndMatchStyle: "Colar e corresponder estilo",
    delete: "Excluir",
    selectAll: "Selecionar tudo",
    view: "Visualizar",
    commandPalette: "Paleta de comandos…",
    findInPage: "Localizar…",
    toggleSidebar: "Alternar barra lateral",
    toggleRightSidebar: "Alternar painel direito",
    toggleQuickChat: "Alternar chat rápido",
    actualSize: "Tamanho real",
    zoomIn: "Aumentar zoom",
    zoomOut: "Diminuir zoom",
    toggleFullScreen: "Tela cheia",
    toggleDevTools: "Ferramentas do desenvolvedor",
    go: "Ir",
    back: "Voltar",
    forward: "Avançar",
    inbox: "Caixa de entrada",
    myIssues: "Minhas tarefas",
    allIssues: "Todas as tarefas",
    projects: "Projetos",
    workflows: "Fluxos de trabalho",
    agents: "Agentes",
    runtimes: "Runtimes locais",
    localDaemonMonitor: "Monitor do Daemon local…",
    window: "Janela",
    minimize: "Minimizar",
    zoom: "Zoom",
    bringAllToFront: "Trazer tudo para a frente",
    help: "Ajuda",
    documentation: "Documentação",
    reportIssue: "Relatar um problema",
  },
};

export function getAppMenuCopy(locale: string): AppMenuCopy {
  return APP_MENU_COPY[resolveDialogLocale(locale)];
}

export interface BuildApplicationMenuOptions {
  platform: NodeJS.Platform;
  appName: string;
  locale: string;
  isDev: boolean;
  updateState: UpdaterDownloadState;
  devToolbar?: {
    visible: boolean;
    onToggle: (visible: boolean) => void;
  };
  onCommand: (command: AppMenuCommand) => void;
  onOpenSettings: () => void;
  onNewWindow: () => void;
  onCloseTab: () => void;
  onZoom: (action: "in" | "out" | "reset") => void;
  onCheckForUpdates: () => void;
  onInstallUpdate: () => void;
  onOpenDocs: () => void;
  onReportIssue: () => void;
}

/**
 * Builds the native OS application menu template.
 *
 * Shortcut ownership avoids double-firing:
 * - Main-owned shortcuts (Cmd/Ctrl+T, Shift+Cmd/Ctrl+T, Cmd/Ctrl+W,
 *   Cmd/Ctrl+Shift+N, Cmd/Ctrl+,, Zoom) are intercepted in `before-input-event`
 *   with `preventDefault()` while keeping visible menu accelerators.
 * - Renderer-owned customizable shortcuts (Cmd/Ctrl+K, Cmd/Ctrl+F, Cmd/Ctrl+B,
 *   Cmd/Ctrl+/, Cmd/Ctrl+J, Shift+Cmd/Ctrl+J, Cmd/Ctrl+[/]) pass
 *   `registerAccelerator: false` so macOS displays the keycap without
 *   intercepting keyboard input or overriding user keybindings.
 * - Electron's default Reload / Force Reload roles are deliberately omitted to
 *   match `keyboard-shortcuts.ts`, which blocks Cmd/Ctrl+R and F5.
 */
export function buildApplicationMenuTemplate(
  options: BuildApplicationMenuOptions,
): MenuItemConstructorOptions[] {
  const {
    platform,
    appName,
    locale,
    isDev,
    updateState,
    devToolbar,
    onCommand,
    onOpenSettings,
    onNewWindow,
    onCloseTab,
    onZoom,
    onCheckForUpdates,
    onInstallUpdate,
    onOpenDocs,
    onReportIssue,
  } = options;

  const isMac = platform === "darwin";
  const copy = getAppMenuCopy(locale);

  const updateItem: MenuItemConstructorOptions =
    updateState.status === "downloaded"
      ? {
          label: copy.restartToUpdate(updateState.version),
          click: () => onInstallUpdate(),
        }
      : {
          label: copy.checkForUpdates,
          click: () => onCheckForUpdates(),
        };

  const viewSubmenu: MenuItemConstructorOptions[] = [
    {
      label: copy.commandPalette,
      accelerator: "CmdOrCtrl+K",
      registerAccelerator: false,
      click: () => onCommand("open-command-palette"),
    },
    {
      label: copy.findInPage,
      accelerator: "CmdOrCtrl+F",
      registerAccelerator: false,
      click: () => onCommand("find-in-page"),
    },
    { type: "separator" },
    {
      label: copy.toggleSidebar,
      accelerator: "CmdOrCtrl+B",
      registerAccelerator: false,
      click: () => onCommand("toggle-sidebar"),
    },
    {
      label: copy.toggleRightSidebar,
      accelerator: "CmdOrCtrl+/",
      registerAccelerator: false,
      click: () => onCommand("toggle-right-sidebar"),
    },
    {
      label: copy.toggleQuickChat,
      accelerator: "CmdOrCtrl+J",
      registerAccelerator: false,
      click: () => onCommand("toggle-chat"),
    },
    { type: "separator" },
    {
      label: copy.actualSize,
      accelerator: "CmdOrCtrl+0",
      click: () => onZoom("reset"),
    },
    {
      label: copy.zoomIn,
      accelerator: "CmdOrCtrl+Plus",
      click: () => onZoom("in"),
    },
    {
      label: copy.zoomOut,
      accelerator: "CmdOrCtrl+-",
      click: () => onZoom("out"),
    },
    { type: "separator" },
    { role: "togglefullscreen", label: copy.toggleFullScreen },
  ];

  if (isDev) {
    viewSubmenu.push(
      { type: "separator" },
      { role: "toggleDevTools", label: copy.toggleDevTools },
    );
  }

  if (devToolbar) {
    viewSubmenu.push(
      { type: "separator" },
      {
        label: DEV_TOOLBAR_MENU_LABEL,
        type: "checkbox",
        checked: devToolbar.visible,
        click: (item) => devToolbar.onToggle(item.checked),
      },
    );
  }

  const fileSubmenu: MenuItemConstructorOptions[] = [
    {
      label: copy.newTab,
      accelerator: "CmdOrCtrl+T",
      click: () => onCommand("new-tab"),
    },
    {
      label: copy.reopenClosedTab,
      accelerator: "CmdOrCtrl+Shift+T",
      click: () => onCommand("reopen-closed-tab"),
    },
    {
      label: copy.newWorkspaceWindow,
      accelerator: "CmdOrCtrl+Shift+N",
      click: () => onNewWindow(),
    },
    { type: "separator" },
    {
      label: copy.newIssue,
      click: () => onCommand("new-issue"),
    },
    {
      label: copy.newChat,
      accelerator: "CmdOrCtrl+Shift+J",
      registerAccelerator: false,
      click: () => onCommand("new-chat"),
    },
    { type: "separator" },
    {
      label: copy.closeTab,
      accelerator: "CmdOrCtrl+W",
      click: () => onCloseTab(),
    },
    {
      role: "close",
      label: copy.closeWindow,
      accelerator: "CmdOrCtrl+Shift+W",
    },
  ];

  if (!isMac) {
    fileSubmenu.push(
      { type: "separator" },
      {
        label: copy.settings,
        accelerator: "CmdOrCtrl+,",
        click: () => onOpenSettings(),
      },
      { type: "separator" },
      { role: "quit", label: copy.quit(appName) },
    );
  }

  const editSubmenu: MenuItemConstructorOptions[] = [
    { role: "undo", label: copy.undo },
    { role: "redo", label: copy.redo },
    { type: "separator" },
    { role: "cut", label: copy.cut },
    { role: "copy", label: copy.copy },
    { role: "paste", label: copy.paste },
    ...(isMac
      ? ([
          { role: "pasteAndMatchStyle", label: copy.pasteAndMatchStyle },
          { role: "delete", label: copy.delete },
          { role: "selectAll", label: copy.selectAll },
        ] satisfies MenuItemConstructorOptions[])
      : ([
          { role: "delete", label: copy.delete },
          { type: "separator" },
          { role: "selectAll", label: copy.selectAll },
        ] satisfies MenuItemConstructorOptions[])),
  ];

  const goSubmenu: MenuItemConstructorOptions[] = [
    {
      label: copy.back,
      accelerator: "CmdOrCtrl+[",
      registerAccelerator: false,
      click: () => onCommand("go-back"),
    },
    {
      label: copy.forward,
      accelerator: "CmdOrCtrl+]",
      registerAccelerator: false,
      click: () => onCommand("go-forward"),
    },
    { type: "separator" },
    { label: copy.inbox, click: () => onCommand("go-inbox") },
    { label: copy.myIssues, click: () => onCommand("go-my-issues") },
    { label: copy.allIssues, click: () => onCommand("go-issues") },
    { label: copy.projects, click: () => onCommand("go-projects") },
    { label: copy.workflows, click: () => onCommand("go-workflows") },
    { label: copy.agents, click: () => onCommand("go-agents") },
    { label: copy.runtimes, click: () => onCommand("go-runtimes") },
    { type: "separator" },
    {
      label: copy.localDaemonMonitor,
      click: () => onCommand("open-daemon-panel"),
    },
  ];

  const windowSubmenu: MenuItemConstructorOptions[] = isMac
    ? [
        { role: "minimize", label: copy.minimize },
        { role: "zoom", label: copy.zoom },
        { type: "separator" },
        { role: "front", label: copy.bringAllToFront },
      ]
    : [{ role: "minimize", label: copy.minimize }];

  const helpSubmenu: MenuItemConstructorOptions[] = [
    { label: copy.documentation, click: () => onOpenDocs() },
    { label: copy.reportIssue, click: () => onReportIssue() },
    ...(!isMac
      ? ([
          { type: "separator" },
          updateItem,
          { role: "about", label: copy.about(appName) },
        ] satisfies MenuItemConstructorOptions[])
      : []),
  ];

  const template: MenuItemConstructorOptions[] = [];

  if (isMac) {
    template.push({
      role: "appMenu",
      label: appName,
      submenu: [
        { role: "about", label: copy.about(appName) },
        updateItem,
        { type: "separator" },
        {
          label: copy.settings,
          accelerator: "CmdOrCtrl+,",
          click: () => onOpenSettings(),
        },
        { type: "separator" },
        { role: "services", label: copy.services },
        { type: "separator" },
        { role: "hide", label: copy.hide(appName) },
        { role: "hideOthers", label: copy.hideOthers },
        { role: "unhide", label: copy.showAll },
        { type: "separator" },
        { role: "quit", label: copy.quit(appName) },
      ],
    });
  }

  template.push(
    { role: "fileMenu", label: copy.file, submenu: fileSubmenu },
    { role: "editMenu", label: copy.edit, submenu: editSubmenu },
    { role: "viewMenu", label: copy.view, submenu: viewSubmenu },
    { label: copy.go, submenu: goSubmenu },
    { role: "windowMenu", label: copy.window, submenu: windowSubmenu },
    { role: "help", label: copy.help, submenu: helpSubmenu },
  );

  return template;
}

export interface ApplicationMenuController {
  rebuild: () => void;
  setLocale: (locale: string) => void;
  setUpdateState: (state: UpdaterDownloadState) => void;
  setDevToolbarVisible: (visible: boolean) => void;
}

export function setupApplicationMenu(options: {
  platform?: NodeJS.Platform;
  appName: string;
  initialLocale: string;
  isDev: boolean;
  devToolbar?: {
    visible: boolean;
    onToggle: (visible: boolean) => void;
  };
  onCommand: (command: AppMenuCommand) => void;
  onOpenSettings: () => void;
  onNewWindow: () => void;
  onCloseTab: () => void;
  onZoom: (action: "in" | "out" | "reset") => void;
  onCheckForUpdates: () => void;
  onInstallUpdate: () => void;
  onOpenDocs: () => void;
  onReportIssue: () => void;
}): ApplicationMenuController {
  const platform = options.platform ?? process.platform;
  let locale = options.initialLocale;
  let updateState: UpdaterDownloadState = { status: "idle" };
  let devToolbarState = options.devToolbar ? { ...options.devToolbar } : undefined;

  const rebuild = () => {
    const template = buildApplicationMenuTemplate({
      platform,
      appName: options.appName,
      locale,
      isDev: options.isDev,
      updateState,
      devToolbar: devToolbarState,
      onCommand: options.onCommand,
      onOpenSettings: options.onOpenSettings,
      onNewWindow: options.onNewWindow,
      onCloseTab: options.onCloseTab,
      onZoom: options.onZoom,
      onCheckForUpdates: options.onCheckForUpdates,
      onInstallUpdate: options.onInstallUpdate,
      onOpenDocs: options.onOpenDocs,
      onReportIssue: options.onReportIssue,
    });
    Menu.setApplicationMenu(Menu.buildFromTemplate(template));
  };

  rebuild();

  return {
    rebuild,
    setLocale(nextLocale: string) {
      if (resolveDialogLocale(nextLocale) === resolveDialogLocale(locale)) return;
      locale = nextLocale;
      rebuild();
    },
    setUpdateState(nextState: UpdaterDownloadState) {
      const same =
        nextState.status === updateState.status &&
        (nextState.status !== "downloaded" ||
          (updateState.status === "downloaded" &&
            nextState.version === updateState.version));
      updateState = nextState;
      if (!same) rebuild();
    },
    setDevToolbarVisible(visible: boolean) {
      if (!devToolbarState || devToolbarState.visible === visible) return;
      devToolbarState = { ...devToolbarState, visible };
      rebuild();
    },
  };
}
