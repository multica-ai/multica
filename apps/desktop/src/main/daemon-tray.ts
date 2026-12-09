import {
  Menu,
  nativeImage,
  Tray,
  type MenuItemConstructorOptions,
  type Rectangle,
} from "electron";
import { join } from "path";
import type { DaemonStatus } from "../shared/daemon-types";
import {
  daemonTaskToTraySummary,
  MAX_TRAY_ACTIVE_TASKS,
  mergeDaemonAndRendererTasks,
  type TrayActiveTaskSummary,
  type TrayPopoverState,
} from "../shared/daemon-tray";
import type { UpdaterDownloadState } from "../shared/updater-types";
import { resolveDialogLocale, type DialogLocale } from "./dialog-locale";

export interface DaemonTrayCopy {
  header: (deviceName?: string) => string;
  statusRunningActive: (tasks: number, runtimes: number) => string;
  statusRunningIdle: (runtimes: number) => string;
  statusStopped: string;
  statusStarting: string;
  statusStopping: string;
  statusInstallingCli: string;
  statusCliNotFound: string;
  statusRecoveryPaused: string;
  statusAuthExpired: string;
  activeTasksHeading: string;
  activeTasksOpenPrompt: (count: number) => string;
  moreTasks: (count: number) => string;
  openMultica: string;
  openDaemonMonitor: string;
  newWorkspaceWindow: string;
  startDaemon: string;
  restartDaemon: string;
  stopDaemon: string;
  signInToReconnect: string;
  managedExternally: string;
  checkForUpdates: string;
  restartToUpdate: (version: string) => string;
  quit: (appName: string) => string;
  tooltip: (appName: string, statusLine: string) => string;
}

const DAEMON_TRAY_COPY: Record<DialogLocale, DaemonTrayCopy> = {
  en: {
    header: (device) => (device ? `Local Daemon · ${device}` : "Local Daemon"),
    statusRunningActive: (tasks, runtimes) =>
      `Running · ${tasks} active ${tasks === 1 ? "task" : "tasks"}${runtimes > 0 ? ` · ${runtimes} ${runtimes === 1 ? "runtime" : "runtimes"}` : ""}`,
    statusRunningIdle: (runtimes) =>
      runtimes > 0
        ? `Running · Idle · ${runtimes} ${runtimes === 1 ? "runtime" : "runtimes"}`
        : "Running · Idle",
    statusStopped: "Stopped · This device is offline",
    statusStarting: "Starting local daemon…",
    statusStopping: "Stopping local daemon…",
    statusInstallingCli: "Setting up local runtime…",
    statusCliNotFound: "Runtime setup failed",
    statusRecoveryPaused: "Recovery paused · Start manually to retry",
    statusAuthExpired: "Sign-in expired · Sign in to reconnect",
    activeTasksHeading: "Active Tasks",
    activeTasksOpenPrompt: (count) =>
      `${count} active ${count === 1 ? "task" : "tasks"} — Open Multica to view`,
    moreTasks: (count) => `+${count} more active…`,
    openMultica: "Open / Focus Multica",
    openDaemonMonitor: "Local Daemon Monitor…",
    newWorkspaceWindow: "New Workspace Window",
    startDaemon: "Start Local Daemon",
    restartDaemon: "Restart Local Daemon",
    stopDaemon: "Stop Local Daemon",
    signInToReconnect: "Sign In to Reconnect…",
    managedExternally: "Managed externally (e.g. WSL2)",
    checkForUpdates: "Check for Updates…",
    restartToUpdate: (version) => `Restart to Update (v${version})…`,
    quit: (appName) => `Quit ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
  },
  "zh-Hans": {
    header: (device) => (device ? `本地 Daemon · ${device}` : "本地 Daemon"),
    statusRunningActive: (tasks, runtimes) =>
      `运行中 · ${tasks} 个任务进行中${runtimes > 0 ? ` · ${runtimes} 个运行时` : ""}`,
    statusRunningIdle: (runtimes) =>
      runtimes > 0 ? `运行中 · 空闲 · ${runtimes} 个运行时` : "运行中 · 空闲",
    statusStopped: "已停止 · 本机离线",
    statusStarting: "正在启动本地 Daemon…",
    statusStopping: "正在停止本地 Daemon…",
    statusInstallingCli: "正在准备本地运行时…",
    statusCliNotFound: "运行时安装失败",
    statusRecoveryPaused: "自动恢复已暂停 · 请手动启动",
    statusAuthExpired: "登录已过期 · 请重新登录",
    activeTasksHeading: "活跃任务（点击直达）",
    activeTasksOpenPrompt: (count) => `${count} 个任务运行中 — 打开 Multica 查看`,
    moreTasks: (count) => `还有 ${count} 个活跃任务…`,
    openMultica: "打开 / 聚焦 Multica",
    openDaemonMonitor: "打开 Daemon 监控面板…",
    newWorkspaceWindow: "新建工作区窗口",
    startDaemon: "启动本地 Daemon",
    restartDaemon: "重启本地 Daemon",
    stopDaemon: "停止本地 Daemon",
    signInToReconnect: "重新登录以恢复连接…",
    managedExternally: "由外部环境托管（如 WSL2）",
    checkForUpdates: "检查更新…",
    restartToUpdate: (version) => `重启以安装更新 (v${version})…`,
    quit: (appName) => `退出 ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
  },
  "zh-Hant": {
    header: (device) => (device ? `本機 Daemon · ${device}` : "本機 Daemon"),
    statusRunningActive: (tasks, runtimes) =>
      `執行中 · ${tasks} 個任務進行中${runtimes > 0 ? ` · ${runtimes} 個執行環境` : ""}`,
    statusRunningIdle: (runtimes) =>
      runtimes > 0 ? `執行中 · 閒置 · ${runtimes} 個執行環境` : "執行中 · 閒置",
    statusStopped: "已停止 · 本機離線",
    statusStarting: "正在啟動本機 Daemon…",
    statusStopping: "正在停止本機 Daemon…",
    statusInstallingCli: "正在準備本機執行環境…",
    statusCliNotFound: "執行環境安裝失敗",
    statusRecoveryPaused: "自動復原已暫停 · 請手動啟動",
    statusAuthExpired: "登入已過期 · 請重新登入",
    activeTasksHeading: "進行中任務（點擊直達）",
    activeTasksOpenPrompt: (count) => `${count} 個任務執行中 — 開啟 Multica 查看`,
    moreTasks: (count) => `另有 ${count} 個進行中任務…`,
    openMultica: "開啟 / 聚焦 Multica",
    openDaemonMonitor: "開啟 Daemon 監控面板…",
    newWorkspaceWindow: "新增工作區視窗",
    startDaemon: "啟動本機 Daemon",
    restartDaemon: "重新啟動本機 Daemon",
    stopDaemon: "停止本機 Daemon",
    signInToReconnect: "重新登入以恢復連線…",
    managedExternally: "由外部環境託管（如 WSL2）",
    checkForUpdates: "檢查更新…",
    restartToUpdate: (version) => `重新啟動以更新 (v${version})…`,
    quit: (appName) => `結束 ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
  },
  ja: {
    header: (device) => (device ? `ローカル Daemon · ${device}` : "ローカル Daemon"),
    statusRunningActive: (tasks, runtimes) =>
      `実行中 · ${tasks} 件のタスク進行中${runtimes > 0 ? ` · ${runtimes} ランタイム` : ""}`,
    statusRunningIdle: (runtimes) =>
      runtimes > 0 ? `実行中 · アイドル · ${runtimes} ランタイム` : "実行中 · アイドル",
    statusStopped: "停止中 · このデバイスはオフライン",
    statusStarting: "ローカル Daemon を起動中…",
    statusStopping: "ローカル Daemon を停止中…",
    statusInstallingCli: "ランタイムを準備中…",
    statusCliNotFound: "ランタイムのセットアップに失敗",
    statusRecoveryPaused: "自動復旧を一時停止中 · 手動で起動してください",
    statusAuthExpired: "サインイン期限切れ · 再ログインが必要です",
    activeTasksHeading: "実行中のタスク",
    activeTasksOpenPrompt: (count) => `${count} 件のタスクが実行中 — Multica を開く`,
    moreTasks: (count) => `ほか ${count} 件…`,
    openMultica: "Multica を開く / フォーカス",
    openDaemonMonitor: "ローカル Daemon モニター…",
    newWorkspaceWindow: "新規ワークスペースウィンドウ",
    startDaemon: "ローカル Daemon を起動",
    restartDaemon: "ローカル Daemon を再起動",
    stopDaemon: "ローカル Daemon を停止",
    signInToReconnect: "再サインインして接続…",
    managedExternally: "外部管理（WSL2 など）",
    checkForUpdates: "アップデートを確認…",
    restartToUpdate: (version) => `再起動してアップデート (v${version})…`,
    quit: (appName) => `${appName} を終了`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
  },
  ko: {
    header: (device) => (device ? `로컬 Daemon · ${device}` : "로컬 Daemon"),
    statusRunningActive: (tasks, runtimes) =>
      `실행 중 · ${tasks}개 작업 진행 중${runtimes > 0 ? ` · ${runtimes}개 런타임` : ""}`,
    statusRunningIdle: (runtimes) =>
      runtimes > 0 ? `실행 중 · 유휴 · ${runtimes}개 런타임` : "실행 중 · 유휴",
    statusStopped: "중지됨 · 오프라인",
    statusStarting: "로컬 Daemon 시작 중…",
    statusStopping: "로컬 Daemon 중지 중…",
    statusInstallingCli: "로컬 런타임 준비 중…",
    statusCliNotFound: "런타임 설치 실패",
    statusRecoveryPaused: "자동 복구 일시 중지 · 수동으로 시작하세요",
    statusAuthExpired: "로그인 만료 · 다시 로그인하세요",
    activeTasksHeading: "진행 중인 작업",
    activeTasksOpenPrompt: (count) => `${count}개 작업 진행 중 — Multica 열기`,
    moreTasks: (count) => `외 ${count}개 작업…`,
    openMultica: "Multica 열기 / 포커스",
    openDaemonMonitor: "로컬 Daemon 모니터…",
    newWorkspaceWindow: "새 워크스페이스 창",
    startDaemon: "로컬 Daemon 시작",
    restartDaemon: "로컬 Daemon 재시작",
    stopDaemon: "로컬 Daemon 중지",
    signInToReconnect: "다시 로그인하여 연결…",
    managedExternally: "외부 관리됨 (예: WSL2)",
    checkForUpdates: "업데이트 확인…",
    restartToUpdate: (version) => `재시작하여 업데이트 (v${version})…`,
    quit: (appName) => `${appName} 종료`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
  },
  fr: {
    header: (device) => (device ? `Daemon local · ${device}` : "Daemon local"),
    statusRunningActive: (tasks, runtimes) =>
      `En cours · ${tasks} ${tasks === 1 ? "tâche active" : "tâches actives"}${runtimes > 0 ? ` · ${runtimes} ${runtimes === 1 ? "runtime" : "runtimes"}` : ""}`,
    statusRunningIdle: (runtimes) =>
      runtimes > 0 ? `En cours · Inactif · ${runtimes} ${runtimes === 1 ? "runtime" : "runtimes"}` : "En cours · Inactif",
    statusStopped: "Arrêté · Cet appareil est hors ligne",
    statusStarting: "Démarrage du daemon local…",
    statusStopping: "Arrêt du daemon local…",
    statusInstallingCli: "Configuration du runtime local…",
    statusCliNotFound: "Échec de l'installation du runtime",
    statusRecoveryPaused: "Reprise auto en pause · Démarrez manuellement",
    statusAuthExpired: "Session expirée · Reconnectez-vous",
    activeTasksHeading: "Tâches actives",
    activeTasksOpenPrompt: (count) => `${count} ${count === 1 ? "tâche active" : "tâches actives"} — Ouvrir Multica`,
    moreTasks: (count) => `+${count} autres…`,
    openMultica: "Ouvrir / Afficher Multica",
    openDaemonMonitor: "Moniteur Daemon local…",
    newWorkspaceWindow: "Nouvelle fenêtre d'espace",
    startDaemon: "Démarrer le Daemon local",
    restartDaemon: "Redémarrer le Daemon local",
    stopDaemon: "Arrêter le Daemon local",
    signInToReconnect: "Se reconnecter…",
    managedExternally: "Géré en externe (ex. WSL2)",
    checkForUpdates: "Rechercher les mises à jour…",
    restartToUpdate: (version) => `Redémarrer pour mettre à jour (v${version})…`,
    quit: (appName) => `Quitter ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
  },
  es: {
    header: (device) => (device ? `Daemon local · ${device}` : "Daemon local"),
    statusRunningActive: (tasks, runtimes) =>
      `Activo · ${tasks} ${tasks === 1 ? "tarea activa" : "tareas activas"}${runtimes > 0 ? ` · ${runtimes} ${runtimes === 1 ? "entorno" : "entornos"}` : ""}`,
    statusRunningIdle: (runtimes) =>
      runtimes > 0 ? `Activo · Inactivo · ${runtimes} ${runtimes === 1 ? "entorno" : "entornos"}` : "Activo · Inactivo",
    statusStopped: "Detenido · Este dispositivo está desconectado",
    statusStarting: "Iniciando daemon local…",
    statusStopping: "Deteniendo daemon local…",
    statusInstallingCli: "Configurando entorno local…",
    statusCliNotFound: "Error al instalar el entorno",
    statusRecoveryPaused: "Recuperación pausada · Inicia manualmente",
    statusAuthExpired: "Sesión caducada · Inicia sesión",
    activeTasksHeading: "Tareas activas",
    activeTasksOpenPrompt: (count) => `${count} ${count === 1 ? "tarea activa" : "tareas activas"} — Abrir Multica`,
    moreTasks: (count) => `+${count} más…`,
    openMultica: "Abrir / Enfocar Multica",
    openDaemonMonitor: "Monitor de Daemon local…",
    newWorkspaceWindow: "Nueva ventana de espacio",
    startDaemon: "Iniciar Daemon local",
    restartDaemon: "Reiniciar Daemon local",
    stopDaemon: "Detener Daemon local",
    signInToReconnect: "Iniciar sesión para reconectar…",
    managedExternally: "Gestionado externamente (ej. WSL2)",
    checkForUpdates: "Buscar actualizaciones…",
    restartToUpdate: (version) => `Reiniciar para actualizar (v${version})…`,
    quit: (appName) => `Salir de ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
  },
  ru: {
    header: (device) => (device ? `Локальный Daemon · ${device}` : "Локальный Daemon"),
    statusRunningActive: (tasks, runtimes) =>
      `Работает · активных задач: ${tasks}${runtimes > 0 ? ` · рантаймов: ${runtimes}` : ""}`,
    statusRunningIdle: (runtimes) =>
      runtimes > 0 ? `Работает · Простой · рантаймов: ${runtimes}` : "Работает · Простой",
    statusStopped: "Остановлен · Устройство не в сети",
    statusStarting: "Запуск локального Daemon…",
    statusStopping: "Остановка локального Daemon…",
    statusInstallingCli: "Подготовка локального рантайма…",
    statusCliNotFound: "Ошибка установки рантайма",
    statusRecoveryPaused: "Автовосстановление приостановлено",
    statusAuthExpired: "Сессия истекла · Войдите снова",
    activeTasksHeading: "Активные задачи",
    activeTasksOpenPrompt: (count) => `Активных задач: ${count} — Открыть Multica`,
    moreTasks: (count) => `Ещё ${count}…`,
    openMultica: "Открыть / Показать Multica",
    openDaemonMonitor: "Монитор локального Daemon…",
    newWorkspaceWindow: "Новое окно пространства",
    startDaemon: "Запустить локальный Daemon",
    restartDaemon: "Перезапустить локальный Daemon",
    stopDaemon: "Остановить локальный Daemon",
    signInToReconnect: "Войти для переподключения…",
    managedExternally: "Управляется извне (напр. WSL2)",
    checkForUpdates: "Проверить обновления…",
    restartToUpdate: (version) => `Перезапустить для обновления (v${version})…`,
    quit: (appName) => `Завершить ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
  },
  "pt-BR": {
    header: (device) => (device ? `Daemon local · ${device}` : "Daemon local"),
    statusRunningActive: (tasks, runtimes) =>
      `Em execução · ${tasks} ${tasks === 1 ? "tarefa ativa" : "tarefas ativas"}${runtimes > 0 ? ` · ${runtimes} ${runtimes === 1 ? "runtime" : "runtimes"}` : ""}`,
    statusRunningIdle: (runtimes) =>
      runtimes > 0 ? `Em execução · Ocioso · ${runtimes} ${runtimes === 1 ? "runtime" : "runtimes"}` : "Em execução · Ocioso",
    statusStopped: "Parado · Este dispositivo está offline",
    statusStarting: "Iniciando daemon local…",
    statusStopping: "Parando daemon local…",
    statusInstallingCli: "Preparando runtime local…",
    statusCliNotFound: "Falha ao instalar runtime",
    statusRecoveryPaused: "Recuperação pausada · Inicie manualmente",
    statusAuthExpired: "Sessão expirada · Faça login novamente",
    activeTasksHeading: "Tarefas ativas",
    activeTasksOpenPrompt: (count) => `${count} ${count === 1 ? "tarefa ativa" : "tarefas ativas"} — Abrir Multica`,
    moreTasks: (count) => `+${count} mais…`,
    openMultica: "Abrir / Focar Multica",
    openDaemonMonitor: "Monitor do Daemon local…",
    newWorkspaceWindow: "Nova janela do espaço",
    startDaemon: "Iniciar Daemon local",
    restartDaemon: "Reiniciar Daemon local",
    stopDaemon: "Parar Daemon local",
    signInToReconnect: "Fazer login para reconectar…",
    managedExternally: "Gerenciado externamente (ex. WSL2)",
    checkForUpdates: "Verificar atualizações…",
    restartToUpdate: (version) => `Reiniciar para atualizar (v${version})…`,
    quit: (appName) => `Encerrar ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
  },
};

export function getDaemonTrayCopy(locale: string): DaemonTrayCopy {
  return DAEMON_TRAY_COPY[resolveDialogLocale(locale)];
}

export type TrayIconAssetName =
  | "trayTemplate.png"
  | "trayMutedTemplate.png"
  | "trayDark.png"
  | "trayMutedDark.png"
  | "trayAlertLight.png"
  | "trayAlertDark.png";

export interface TrayVisualState {
  iconFile: TrayIconAssetName;
  isTemplate: boolean;
  /** Shown beside the macOS menu bar icon via `tray.setTitle`. Empty when idle or non-macOS. */
  title: string;
  activeCount: number;
}

function resolveEffectiveActiveCount(
  status: DaemonStatus,
  activeTasks: readonly TrayActiveTaskSummary[],
): number {
  if (status.state !== "running") return 0;
  // `/health` active_task_count is authoritative for the local daemon. When it
  // explicitly reports 0 (idle), do not let a lagging renderer task snapshot
  // inflate the tray badge or show stale entries.
  if (
    typeof status.activeTaskCount === "number" &&
    Number.isFinite(status.activeTaskCount) &&
    status.activeTaskCount >= 0
  ) {
    return Math.floor(status.activeTaskCount);
  }
  return activeTasks.length;
}

export function resolveTrayVisualState(
  status: DaemonStatus,
  activeTasks: readonly TrayActiveTaskSummary[],
  platform: NodeJS.Platform,
  isDark: boolean,
  showTaskCount = false,
  unreadInboxCount = 0,
): TrayVisualState {
  const activeCount = resolveEffectiveActiveCount(status, activeTasks);
  const isMac = platform === "darwin";
  const title = isMac
    ? [
        showTaskCount && activeCount > 0 ? String(activeCount) : "",
        unreadInboxCount > 0 && status.state !== "auth_expired" ? `✉︎ ${unreadInboxCount}` : "",
      ].filter(Boolean).join(" · ")
    : "";

  if (
    status.state === "auth_expired" ||
    status.state === "cli_not_found" ||
    status.state === "recovery_paused"
  ) {
    return {
      iconFile: isDark ? "trayAlertDark.png" : "trayAlertLight.png",
      isTemplate: false,
      title,
      activeCount: 0,
    };
  }

  if (status.state === "running") {
    return {
      iconFile: isMac
        ? "trayTemplate.png"
        : isDark
          ? "trayDark.png"
          : "trayTemplate.png",
      isTemplate: isMac,
      title,
      activeCount,
    };
  }

  return {
    iconFile: isMac
      ? "trayMutedTemplate.png"
      : isDark
        ? "trayMutedDark.png"
        : "trayMutedTemplate.png",
    isTemplate: isMac,
    title,
    activeCount: 0,
  };
}

export function formatDaemonStatusLine(
  status: DaemonStatus,
  activeCount: number,
  copy: DaemonTrayCopy,
): string {
  const runtimeCount = status.agents?.length ?? 0;
  switch (status.state) {
    case "running":
      return activeCount > 0
        ? copy.statusRunningActive(activeCount, runtimeCount)
        : copy.statusRunningIdle(runtimeCount);
    case "stopped":
      return copy.statusStopped;
    case "starting":
      return copy.statusStarting;
    case "stopping":
      return copy.statusStopping;
    case "installing_cli":
      return copy.statusInstallingCli;
    case "cli_not_found":
      return copy.statusCliNotFound;
    case "recovery_paused":
      return copy.statusRecoveryPaused;
    case "auth_expired":
      return copy.statusAuthExpired;
  }
}

export function formatTrayTaskLabel(task: TrayActiveTaskSummary): string {
  const headline = task.identifier
    ? task.title.startsWith(task.identifier)
      ? task.title
      : `${task.identifier} · ${task.title}`
    : task.title;
  const trimmed =
    headline.length > 44 ? `${headline.slice(0, 43)}…` : headline;
  return `${trimmed}  (${task.agentName})`;
}

export interface BuildDaemonTrayMenuOptions {
  appName: string;
  locale: string;
  status: DaemonStatus;
  activeTasks: readonly TrayActiveTaskSummary[];
  updateState: UpdaterDownloadState;
  onFocusApp: () => void;
  onOpenTask: (task: TrayActiveTaskSummary) => void;
  onOpenDaemonMonitor: () => void;
  onNewWorkspaceWindow: () => void;
  onStartDaemon: () => void;
  onRestartDaemon: () => void;
  onStopDaemon: () => void;
  onCheckForUpdates: () => void;
  onInstallUpdate: () => void;
  onQuit: () => void;
}

export function buildDaemonTrayMenuTemplate(
  options: BuildDaemonTrayMenuOptions,
): MenuItemConstructorOptions[] {
  const {
    appName,
    locale,
    status,
    activeTasks,
    updateState,
    onFocusApp,
    onOpenTask,
    onOpenDaemonMonitor,
    onNewWorkspaceWindow,
    onStartDaemon,
    onRestartDaemon,
    onStopDaemon,
    onCheckForUpdates,
    onInstallUpdate,
    onQuit,
  } = options;

  const copy = getDaemonTrayCopy(locale);
  const activeCount = resolveEffectiveActiveCount(status, activeTasks);
  const statusLine = formatDaemonStatusLine(status, activeCount, copy);

  const items: MenuItemConstructorOptions[] = [
    { label: copy.header(status.deviceName), enabled: false },
    { label: statusLine, enabled: false },
  ];

  // Active tasks section
  if (status.state === "running" && activeCount > 0) {
    items.push({ type: "separator" });
    if (activeTasks.length > 0) {
      items.push({ label: copy.activeTasksHeading, enabled: false });
      const visible = activeTasks.slice(0, MAX_TRAY_ACTIVE_TASKS);
      for (const task of visible) {
        items.push({
          label: formatTrayTaskLabel(task),
          click: () => onOpenTask(task),
        });
      }
      const hiddenCount = Math.max(
        activeTasks.length - visible.length,
        activeCount - visible.length,
      );
      if (hiddenCount > 0) {
        items.push({
          label: copy.moreTasks(hiddenCount),
          click: () => onOpenDaemonMonitor(),
        });
      }
    } else {
      items.push({
        label: copy.activeTasksOpenPrompt(activeCount),
        click: () => onFocusApp(),
      });
    }
  }

  // Window shortcuts
  items.push(
    { type: "separator" },
    { label: copy.openMultica, click: () => onFocusApp() },
    { label: copy.openDaemonMonitor, click: () => onOpenDaemonMonitor() },
    { label: copy.newWorkspaceWindow, click: () => onNewWorkspaceWindow() },
  );

  // Daemon lifecycle controls
  items.push({ type: "separator" });
  if (status.externallyManaged) {
    items.push({ label: copy.managedExternally, enabled: false });
  } else if (status.state === "running") {
    items.push(
      { label: copy.restartDaemon, click: () => onRestartDaemon() },
      { label: copy.stopDaemon, click: () => onStopDaemon() },
    );
  } else if (status.state === "auth_expired") {
    items.push({ label: copy.signInToReconnect, click: () => onFocusApp() });
  } else if (
    status.state === "stopped" ||
    status.state === "recovery_paused" ||
    status.state === "cli_not_found"
  ) {
    items.push({ label: copy.startDaemon, click: () => onStartDaemon() });
  } else {
    // starting / stopping / installing_cli
    items.push({ label: statusLine, enabled: false });
  }

  // Updates + Quit
  items.push(
    { type: "separator" },
    updateState.status === "downloaded"
      ? {
          label: copy.restartToUpdate(updateState.version),
          click: () => onInstallUpdate(),
        }
      : {
          label: copy.checkForUpdates,
          click: () => onCheckForUpdates(),
        },
    { label: copy.quit(appName), click: () => onQuit() },
  );

  return items;
}

export interface DaemonTrayController {
  setStatus: (status: DaemonStatus) => void;
  setActiveTasksForWindow: (windowId: number, tasks: TrayActiveTaskSummary[]) => void;
  clearWindowTasks: (windowId: number) => void;
  setUpdateState: (state: UpdaterDownloadState) => void;
  setLocale: (locale: string) => void;
  setDark: (isDark: boolean) => void;
  setShowTaskCount: (show: boolean) => void;
  setUnreadInboxCount: (count: number) => void;
  setCanStopTask: (canStop: boolean) => void;
  getPopoverState: () => TrayPopoverState;
  destroy: () => void;
}

const TRAY_ICONS_DIR = join(__dirname, "../../resources/tray").replace(
  "app.asar",
  "app.asar.unpacked",
);

export function setupDaemonTray(options: {
  platform?: NodeJS.Platform;
  appName: string;
  initialLocale: string;
  initialIsDark: boolean;
  initialShowTaskCount?: boolean;
  onFocusApp: () => void;
  onOpenTask: (task: TrayActiveTaskSummary) => void;
  onOpenDaemonMonitor: () => void;
  onNewWorkspaceWindow: () => void;
  onStartDaemon: () => void;
  onRestartDaemon: () => void;
  onStopDaemon: () => void;
  onCheckForUpdates: () => void;
  onInstallUpdate: () => void;
  onQuit: () => void;
  onTogglePopover?: (trayBounds: Rectangle) => void;
  onHidePopover?: () => void;
  onStateChange?: (state: TrayPopoverState) => void;
}): DaemonTrayController {
  const platform = options.platform ?? process.platform;
  let locale = options.initialLocale;
  let isDark = options.initialIsDark;
  let showTaskCount = options.initialShowTaskCount ?? false;
  let unreadInboxCount = 0;
  let canStopTask = false;
  let status: DaemonStatus = { state: "installing_cli" };
  let updateState: UpdaterDownloadState = { status: "idle" };
  const tasksByWindow = new Map<number, TrayActiveTaskSummary[]>();
  let destroyed = false;

  const iconCache = new Map<string, Electron.NativeImage>();
  const loadIcon = (
    asset: TrayIconAssetName,
    isTemplate: boolean,
  ): Electron.NativeImage => {
    const key = `${asset}:${isTemplate ? "t" : "n"}`;
    const cached = iconCache.get(key);
    if (cached) return cached;
    const img = nativeImage.createFromPath(join(TRAY_ICONS_DIR, asset));
    if (platform === "darwin") {
      img.setTemplateImage(isTemplate);
    }
    iconCache.set(key, img);
    return img;
  };

  const mergedRendererTasks = (): TrayActiveTaskSummary[] => {
    const seen = new Set<string>();
    const out: TrayActiveTaskSummary[] = [];
    for (const list of tasksByWindow.values()) {
      for (const item of list) {
        if (seen.has(item.taskId)) continue;
        seen.add(item.taskId);
        out.push(item);
      }
    }
    return out;
  };

  const resolvedActiveTasks = (): TrayActiveTaskSummary[] => {
    if (status.state !== "running") return [];
    const merged = mergeDaemonAndRendererTasks(
      status.activeTasks,
      mergedRendererTasks(),
    );
    const effectiveCount = resolveEffectiveActiveCount(status, merged);
    if (effectiveCount === 0) return [];
    return merged;
  };

  const resolvedRecentTasks = (): TrayActiveTaskSummary[] =>
    (status.recentTasks ?? []).map(daemonTaskToTraySummary);

  const buildPopoverState = (): TrayPopoverState => {
    const activeTasks = resolvedActiveTasks();
    const activeCount = resolveEffectiveActiveCount(status, activeTasks);
    return {
      appName: options.appName,
      locale,
      isDark,
      status,
      activeCount,
      activeTasks,
      recentTasks: resolvedRecentTasks(),
      unreadInboxCount,
      updateState,
      canStopTask,
    };
  };

  const buildContextMenu = (tasks: TrayActiveTaskSummary[]) =>
    Menu.buildFromTemplate(
      buildDaemonTrayMenuTemplate({
        appName: options.appName,
        locale,
        status,
        activeTasks: tasks,
        updateState,
        onFocusApp: options.onFocusApp,
        onOpenTask: options.onOpenTask,
        onOpenDaemonMonitor: options.onOpenDaemonMonitor,
        onNewWorkspaceWindow: options.onNewWorkspaceWindow,
        onStartDaemon: options.onStartDaemon,
        onRestartDaemon: options.onRestartDaemon,
        onStopDaemon: options.onStopDaemon,
        onCheckForUpdates: options.onCheckForUpdates,
        onInstallUpdate: options.onInstallUpdate,
        onQuit: options.onQuit,
      }),
    );

  const initialVisual = resolveTrayVisualState(
    status,
    [],
    platform,
    isDark,
    showTaskCount,
  );
  const tray = new Tray(loadIcon(initialVisual.iconFile, initialVisual.isTemplate));

  const usePopover = Boolean(options.onTogglePopover);
  if (usePopover) {
    tray.on("click", (_event, bounds) => {
      options.onTogglePopover?.(bounds);
    });
    tray.on("right-click", () => {
      options.onHidePopover?.();
      tray.popUpContextMenu(buildContextMenu(resolvedActiveTasks()));
    });
  } else if (platform !== "darwin") {
    // Fallback mode (no popover): Windows/Linux left-click focuses main window,
    // right-click opens context menu automatically via setContextMenu.
    tray.on("click", () => options.onFocusApp());
  }

  let lastIconKey = `${initialVisual.iconFile}:${initialVisual.isTemplate}`;
  let lastTitle = "";

  const refresh = () => {
    if (destroyed || tray.isDestroyed()) return;
    const tasks = resolvedActiveTasks();
    const visual = resolveTrayVisualState(
      status,
      tasks,
      platform,
      isDark,
      showTaskCount,
      unreadInboxCount,
    );
    const iconKey = `${visual.iconFile}:${visual.isTemplate}`;
    if (iconKey !== lastIconKey) {
      lastIconKey = iconKey;
      tray.setImage(loadIcon(visual.iconFile, visual.isTemplate));
    }
    if (platform === "darwin" && visual.title !== lastTitle) {
      lastTitle = visual.title;
      tray.setTitle(visual.title, { fontType: "monospacedDigit" });
    }
    const copy = getDaemonTrayCopy(locale);
    const statusLine = formatDaemonStatusLine(status, visual.activeCount, copy);
    tray.setToolTip(copy.tooltip(options.appName, statusLine));
    if (!usePopover) {
      tray.setContextMenu(buildContextMenu(tasks));
    }
    options.onStateChange?.(buildPopoverState());
  };

  refresh();

  return {
    setStatus(nextStatus: DaemonStatus) {
      status = nextStatus;
      refresh();
    },
    setActiveTasksForWindow(windowId: number, tasks: TrayActiveTaskSummary[]) {
      if (tasks.length === 0) {
        if (!tasksByWindow.has(windowId)) return;
        tasksByWindow.delete(windowId);
      } else {
        tasksByWindow.set(windowId, tasks);
      }
      refresh();
    },
    clearWindowTasks(windowId: number) {
      if (!tasksByWindow.delete(windowId)) return;
      refresh();
    },
    setUpdateState(nextState: UpdaterDownloadState) {
      updateState = nextState;
      refresh();
    },
    setLocale(nextLocale: string) {
      if (resolveDialogLocale(nextLocale) === resolveDialogLocale(locale)) return;
      locale = nextLocale;
      refresh();
    },
    setDark(nextIsDark: boolean) {
      if (nextIsDark === isDark) return;
      isDark = nextIsDark;
      refresh();
    },
    setShowTaskCount(nextShow: boolean) {
      if (nextShow === showTaskCount) return;
      showTaskCount = nextShow;
      refresh();
    },
    setUnreadInboxCount(nextCount: number) {
      const normalized =
        typeof nextCount === "number" && Number.isFinite(nextCount)
          ? Math.max(0, Math.floor(nextCount))
          : 0;
      if (normalized === unreadInboxCount) return;
      unreadInboxCount = normalized;
      refresh();
    },
    setCanStopTask(nextCanStop: boolean) {
      if (nextCanStop === canStopTask) return;
      canStopTask = nextCanStop;
      options.onStateChange?.(buildPopoverState());
    },
    getPopoverState: buildPopoverState,
    destroy() {
      if (destroyed) return;
      destroyed = true;
      if (!tray.isDestroyed()) {
        tray.destroy();
      }
    },
  };
}
