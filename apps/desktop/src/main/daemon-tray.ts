import {
  Menu,
  nativeImage,
  Tray,
  type MenuItemConstructorOptions,
  type MessageBoxOptions,
} from "electron";
import { join } from "path";
import type { DaemonStatus } from "../shared/daemon-types";
import {
  daemonTaskToTraySummary,
  MAX_TRAY_ACTIVE_TASKS,
  MAX_TRAY_RECENT_TASKS,
  mergeDaemonAndRendererTasks,
  type TrayActiveTaskSummary,
} from "../shared/daemon-tray";
import type { UpdaterDownloadState } from "../shared/updater-types";
import { confirmationButtons } from "./confirm-dialog";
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
  recentRuns: string;
  waitingLocalDir: string;
  taskCompleted: string;
  taskFailed: string;
  taskCancelled: string;
  fallbackChatTitle: string;
  fallbackDocTitle: string;
  fallbackAutopilotTitle: string;
  fallbackQuickCreateTitle: string;
  fallbackAgentTitle: string;
  openMultica: string;
  newIssue: string;
  inboxUnread: (count: number) => string;
  newWorkspaceWindow: string;
  viewDaemonLogs: string;
  daemonSettings: string;
  startDaemon: string;
  restartDaemon: string;
  stopDaemon: string;
  signInToReconnect: string;
  managedExternally: string;
  checkForUpdates: string;
  restartToUpdate: (version: string) => string;
  quit: (appName: string) => string;
  tooltip: (appName: string, statusLine: string) => string;
  stopConfirmTitle: string;
  stopConfirmMessage: (count: number) => string;
  stopConfirmDetail: string;
  cancel: string;
  stopConfirmAction: string;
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
    recentRuns: "Recent Runs",
    waitingLocalDir: "Waiting for local directory",
    taskCompleted: "Completed",
    taskFailed: "Failed",
    taskCancelled: "Cancelled",
    fallbackChatTitle: "Chat session",
    fallbackDocTitle: "Doc discussion",
    fallbackAutopilotTitle: "Autopilot run",
    fallbackQuickCreateTitle: "Creating issue",
    fallbackAgentTitle: "Agent run",
    openMultica: "Open Multica",
    newIssue: "New Issue…",
    inboxUnread: (count) => `Inbox (${count} unread)`,
    newWorkspaceWindow: "New Workspace Window",
    viewDaemonLogs: "View Daemon Logs…",
    daemonSettings: "Daemon Settings…",
    startDaemon: "Start Local Daemon",
    restartDaemon: "Restart Local Daemon",
    stopDaemon: "Stop Local Daemon",
    signInToReconnect: "Sign In to Reconnect…",
    managedExternally: "Managed externally (e.g. WSL2)",
    checkForUpdates: "Check for Updates…",
    restartToUpdate: (version) => `Restart to Update (v${version})…`,
    quit: (appName) => `Quit ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
    stopConfirmTitle: "Stop Local Daemon",
    stopConfirmMessage: (count) =>
      `${count} ${count === 1 ? "task is" : "tasks are"} currently running on this device.`,
    stopConfirmDetail: "Stopping the local daemon now will interrupt active runs.",
    cancel: "Cancel",
    stopConfirmAction: "Stop Daemon",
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
    activeTasksHeading: "活跃任务",
    activeTasksOpenPrompt: (count) => `${count} 个任务运行中 — 打开 Multica 查看`,
    moreTasks: (count) => `还有 ${count} 个活跃任务…`,
    recentRuns: "最近运行",
    waitingLocalDir: "等待本地目录",
    taskCompleted: "已完成",
    taskFailed: "失败",
    taskCancelled: "已取消",
    fallbackChatTitle: "对话会话",
    fallbackDocTitle: "文档讨论",
    fallbackAutopilotTitle: "Autopilot 运行",
    fallbackQuickCreateTitle: "正在创建 Issue",
    fallbackAgentTitle: "智能体运行",
    openMultica: "打开 Multica",
    newIssue: "新建 Issue…",
    inboxUnread: (count) => `收件箱（${count} 条未读）`,
    newWorkspaceWindow: "新建工作区窗口",
    viewDaemonLogs: "查看 Daemon 日志…",
    daemonSettings: "Daemon 设置…",
    startDaemon: "启动本地 Daemon",
    restartDaemon: "重启本地 Daemon",
    stopDaemon: "停止本地 Daemon",
    signInToReconnect: "重新登录以恢复连接…",
    managedExternally: "由外部环境托管（如 WSL2）",
    checkForUpdates: "检查更新…",
    restartToUpdate: (version) => `重启以安装更新 (v${version})…`,
    quit: (appName) => `退出 ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
    stopConfirmTitle: "停止本地 Daemon",
    stopConfirmMessage: (count) => `当前有 ${count} 个任务正在此设备上运行。`,
    stopConfirmDetail: "立即停止本地 Daemon 会中断这些正在运行的任务。",
    cancel: "取消",
    stopConfirmAction: "仍然停止",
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
    activeTasksHeading: "進行中任務",
    activeTasksOpenPrompt: (count) => `${count} 個任務執行中 — 開啟 Multica 查看`,
    moreTasks: (count) => `另有 ${count} 個進行中任務…`,
    recentRuns: "最近執行",
    waitingLocalDir: "等待本機目錄",
    taskCompleted: "已完成",
    taskFailed: "失敗",
    taskCancelled: "已取消",
    fallbackChatTitle: "對話工作階段",
    fallbackDocTitle: "文件討論",
    fallbackAutopilotTitle: "Autopilot 執行",
    fallbackQuickCreateTitle: "正在建立 Issue",
    fallbackAgentTitle: "智能體執行",
    openMultica: "開啟 Multica",
    newIssue: "新增 Issue…",
    inboxUnread: (count) => `收件匣（${count} 則未讀）`,
    newWorkspaceWindow: "新增工作區視窗",
    viewDaemonLogs: "檢視 Daemon 日誌…",
    daemonSettings: "Daemon 設定…",
    startDaemon: "啟動本機 Daemon",
    restartDaemon: "重新啟動本機 Daemon",
    stopDaemon: "停止本機 Daemon",
    signInToReconnect: "重新登入以恢復連線…",
    managedExternally: "由外部環境託管（如 WSL2）",
    checkForUpdates: "檢查更新…",
    restartToUpdate: (version) => `重新啟動以更新 (v${version})…`,
    quit: (appName) => `結束 ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
    stopConfirmTitle: "停止本機 Daemon",
    stopConfirmMessage: (count) => `目前有 ${count} 個任務正在此裝置上執行。`,
    stopConfirmDetail: "立即停止本機 Daemon 將會中斷這些進行中的任務。",
    cancel: "取消",
    stopConfirmAction: "仍然停止",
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
    recentRuns: "最近の実行",
    waitingLocalDir: "ローカルディレクトリ待機中",
    taskCompleted: "完了",
    taskFailed: "失敗",
    taskCancelled: "キャンセル",
    fallbackChatTitle: "チャットセッション",
    fallbackDocTitle: "ドキュメントの議論",
    fallbackAutopilotTitle: "Autopilot 実行",
    fallbackQuickCreateTitle: "Issue を作成中",
    fallbackAgentTitle: "エージェント実行",
    openMultica: "Multica を開く",
    newIssue: "新規 Issue…",
    inboxUnread: (count) => `受信トレイ（${count} 件未読）`,
    newWorkspaceWindow: "新規ワークスペースウィンドウ",
    viewDaemonLogs: "Daemon ログを表示…",
    daemonSettings: "Daemon 設定…",
    startDaemon: "ローカル Daemon を起動",
    restartDaemon: "ローカル Daemon を再起動",
    stopDaemon: "ローカル Daemon を停止",
    signInToReconnect: "再サインインして接続…",
    managedExternally: "外部管理（WSL2 など）",
    checkForUpdates: "アップデートを確認…",
    restartToUpdate: (version) => `再起動してアップデート (v${version})…`,
    quit: (appName) => `${appName} を終了`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
    stopConfirmTitle: "ローカル Daemon を停止",
    stopConfirmMessage: (count) => `このデバイスで ${count} 件のタスクが実行中です。`,
    stopConfirmDetail: "今すぐローカル Daemon を停止すると、実行中のタスクは中断されます。",
    cancel: "キャンセル",
    stopConfirmAction: "強制停止",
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
    recentRuns: "최근 실행",
    waitingLocalDir: "로컬 디렉터리 대기 중",
    taskCompleted: "완료",
    taskFailed: "실패",
    taskCancelled: "취소됨",
    fallbackChatTitle: "채팅 세션",
    fallbackDocTitle: "문서 토론",
    fallbackAutopilotTitle: "Autopilot 실행",
    fallbackQuickCreateTitle: "Issue 생성 중",
    fallbackAgentTitle: "에이전트 실행",
    openMultica: "Multica 열기",
    newIssue: "새 Issue…",
    inboxUnread: (count) => `받은 편지함 (읽지 않음 ${count}개)`,
    newWorkspaceWindow: "새 워크스페이스 창",
    viewDaemonLogs: "Daemon 로그 보기…",
    daemonSettings: "Daemon 설정…",
    startDaemon: "로컬 Daemon 시작",
    restartDaemon: "로컬 Daemon 재시작",
    stopDaemon: "로컬 Daemon 중지",
    signInToReconnect: "다시 로그인하여 연결…",
    managedExternally: "외부 관리됨 (예: WSL2)",
    checkForUpdates: "업데이트 확인…",
    restartToUpdate: (version) => `재시작하여 업데이트 (v${version})…`,
    quit: (appName) => `${appName} 종료`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
    stopConfirmTitle: "로컬 Daemon 중지",
    stopConfirmMessage: (count) => `이 기기에서 ${count}개의 작업이 실행 중입니다.`,
    stopConfirmDetail: "지금 로컬 Daemon을 중지하면 진행 중인 작업이 중단됩니다.",
    cancel: "취소",
    stopConfirmAction: "중지",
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
    statusCliNotFound: "Échec de l’installation du runtime",
    statusRecoveryPaused: "Reprise auto en pause · Démarrez manuellement",
    statusAuthExpired: "Session expirée · Reconnectez-vous",
    activeTasksHeading: "Tâches actives",
    activeTasksOpenPrompt: (count) => `${count} ${count === 1 ? "tâche active" : "tâches actives"} — Ouvrir Multica`,
    moreTasks: (count) => `+${count} autres…`,
    recentRuns: "Exécutions récentes",
    waitingLocalDir: "En attente du dossier local",
    taskCompleted: "Terminée",
    taskFailed: "Échec",
    taskCancelled: "Annulée",
    fallbackChatTitle: "Session de chat",
    fallbackDocTitle: "Discussion de document",
    fallbackAutopilotTitle: "Exécution Autopilot",
    fallbackQuickCreateTitle: "Création de ticket",
    fallbackAgentTitle: "Exécution d’agent",
    openMultica: "Ouvrir Multica",
    newIssue: "Nouveau ticket…",
    inboxUnread: (count) => `Boîte de réception (${count} non ${count === 1 ? "lu" : "lus"})`,
    newWorkspaceWindow: "Nouvelle fenêtre d’espace",
    viewDaemonLogs: "Voir les journaux du Daemon…",
    daemonSettings: "Paramètres du Daemon…",
    startDaemon: "Démarrer le Daemon local",
    restartDaemon: "Redémarrer le Daemon local",
    stopDaemon: "Arrêter le Daemon local",
    signInToReconnect: "Se reconnecter…",
    managedExternally: "Géré en externe (ex. WSL2)",
    checkForUpdates: "Rechercher les mises à jour…",
    restartToUpdate: (version) => `Redémarrer pour mettre à jour (v${version})…`,
    quit: (appName) => `Quitter ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
    stopConfirmTitle: "Arrêter le Daemon local",
    stopConfirmMessage: (count) =>
      `${count} ${count === 1 ? "tâche est en cours" : "tâches sont en cours"} sur cet appareil.`,
    stopConfirmDetail: "L’arrêt immédiat du daemon local interrompra les exécutions en cours.",
    cancel: "Annuler",
    stopConfirmAction: "Arrêter quand même",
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
    recentRuns: "Ejecuciones recientes",
    waitingLocalDir: "Esperando directorio local",
    taskCompleted: "Completada",
    taskFailed: "Error",
    taskCancelled: "Cancelada",
    fallbackChatTitle: "Sesión de chat",
    fallbackDocTitle: "Debate de documento",
    fallbackAutopilotTitle: "Ejecución de Autopilot",
    fallbackQuickCreateTitle: "Creando issue",
    fallbackAgentTitle: "Ejecución de agente",
    openMultica: "Abrir Multica",
    newIssue: "Nuevo issue…",
    inboxUnread: (count) => `Bandeja de entrada (${count} sin leer)`,
    newWorkspaceWindow: "Nueva ventana de espacio",
    viewDaemonLogs: "Ver registros del Daemon…",
    daemonSettings: "Ajustes del Daemon…",
    startDaemon: "Iniciar Daemon local",
    restartDaemon: "Reiniciar Daemon local",
    stopDaemon: "Detener Daemon local",
    signInToReconnect: "Iniciar sesión para reconectar…",
    managedExternally: "Gestionado externamente (ej. WSL2)",
    checkForUpdates: "Buscar actualizaciones…",
    restartToUpdate: (version) => `Reiniciar para actualizar (v${version})…`,
    quit: (appName) => `Salir de ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
    stopConfirmTitle: "Detener Daemon local",
    stopConfirmMessage: (count) =>
      `Hay ${count} ${count === 1 ? "tarea activa" : "tareas activas"} en este dispositivo.`,
    stopConfirmDetail: "Detener el daemon local ahora interrumpirá las ejecuciones activas.",
    cancel: "Cancelar",
    stopConfirmAction: "Detener igualmente",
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
    recentRuns: "Недавние запуски",
    waitingLocalDir: "Ожидание локального каталога",
    taskCompleted: "Завершено",
    taskFailed: "Ошибка",
    taskCancelled: "Отменено",
    fallbackChatTitle: "Сессия чата",
    fallbackDocTitle: "Обсуждение документа",
    fallbackAutopilotTitle: "Запуск Autopilot",
    fallbackQuickCreateTitle: "Создание задачи",
    fallbackAgentTitle: "Запуск агента",
    openMultica: "Открыть Multica",
    newIssue: "Новая задача…",
    inboxUnread: (count) => `Входящие (непрочитано: ${count})`,
    newWorkspaceWindow: "Новое окно пространства",
    viewDaemonLogs: "Открыть логи Daemon…",
    daemonSettings: "Настройки Daemon…",
    startDaemon: "Запустить локальный Daemon",
    restartDaemon: "Перезапустить локальный Daemon",
    stopDaemon: "Остановить локальный Daemon",
    signInToReconnect: "Войти для переподключения…",
    managedExternally: "Управляется извне (напр. WSL2)",
    checkForUpdates: "Проверить обновления…",
    restartToUpdate: (version) => `Перезапустить для обновления (v${version})…`,
    quit: (appName) => `Завершить ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
    stopConfirmTitle: "Остановить локальный Daemon",
    stopConfirmMessage: (count) => `На этом устройстве выполняется задач: ${count}.`,
    stopConfirmDetail: "Остановка локального Daemon сейчас прервёт активные запуски.",
    cancel: "Отмена",
    stopConfirmAction: "Остановить",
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
    recentRuns: "Execuções recentes",
    waitingLocalDir: "Aguardando diretório local",
    taskCompleted: "Concluída",
    taskFailed: "Falhou",
    taskCancelled: "Cancelada",
    fallbackChatTitle: "Sessão de chat",
    fallbackDocTitle: "Discussão de documento",
    fallbackAutopilotTitle: "Execução do Autopilot",
    fallbackQuickCreateTitle: "Criando issue",
    fallbackAgentTitle: "Execução de agente",
    openMultica: "Abrir Multica",
    newIssue: "Nova issue…",
    inboxUnread: (count) => `Caixa de entrada (${count} não ${count === 1 ? "lida" : "lidas"})`,
    newWorkspaceWindow: "Nova janela do espaço",
    viewDaemonLogs: "Ver logs do Daemon…",
    daemonSettings: "Configurações do Daemon…",
    startDaemon: "Iniciar Daemon local",
    restartDaemon: "Reiniciar Daemon local",
    stopDaemon: "Parar Daemon local",
    signInToReconnect: "Fazer login para reconectar…",
    managedExternally: "Gerenciado externamente (ex. WSL2)",
    checkForUpdates: "Verificar atualizações…",
    restartToUpdate: (version) => `Reiniciar para atualizar (v${version})…`,
    quit: (appName) => `Encerrar ${appName}`,
    tooltip: (appName, statusLine) => `${appName} — ${statusLine}`,
    stopConfirmTitle: "Parar Daemon local",
    stopConfirmMessage: (count) =>
      `Há ${count} ${count === 1 ? "tarefa ativa" : "tarefas ativas"} neste dispositivo.`,
    stopConfirmDetail: "Parar o daemon local agora interromperá as execuções ativas.",
    cancel: "Cancelar",
    stopConfirmAction: "Parar mesmo assim",
  },
};

export function getDaemonTrayCopy(locale: string): DaemonTrayCopy {
  return DAEMON_TRAY_COPY[resolveDialogLocale(locale)];
}

export function stopDaemonConfirmationOptions(
  locale: string,
  activeCount: number,
  platform?: NodeJS.Platform,
): MessageBoxOptions {
  const copy = getDaemonTrayCopy(locale);
  return {
    type: "warning",
    title: copy.stopConfirmTitle,
    message: copy.stopConfirmMessage(activeCount),
    detail: copy.stopConfirmDetail,
    ...confirmationButtons(copy.stopConfirmAction, copy.cancel, platform),
  };
}

export type TrayIconAssetName =
  | "trayTemplate.png"
  | "trayMutedTemplate.png"
  | "trayDark.png"
  | "trayMutedDark.png"
  | "trayAlertLight.png"
  | "trayAlertDark.png"
  | "trayLinux.png"
  | "trayMutedLinux.png"
  | "trayAlertLinux.png";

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
): TrayVisualState {
  const activeCount = resolveEffectiveActiveCount(status, activeTasks);
  const isMac = platform === "darwin";
  // Linux panels can stay dark with light windows (e.g. Ubuntu GNOME).
  // Give the glyph its own contrasting background on either panel color.
  const isLinux = platform === "linux";

  if (
    status.state === "auth_expired" ||
    status.state === "cli_not_found" ||
    status.state === "recovery_paused"
  ) {
    return {
      iconFile: isLinux
        ? "trayAlertLinux.png"
        : isDark
          ? "trayAlertDark.png"
          : "trayAlertLight.png",
      isTemplate: false,
      title: "",
      activeCount: 0,
    };
  }

  if (status.state === "running") {
    return {
      iconFile: isLinux
        ? "trayLinux.png"
        : !isMac && isDark
          ? "trayDark.png"
          : "trayTemplate.png",
      isTemplate: isMac,
      title: isMac && showTaskCount && activeCount > 0 ? String(activeCount) : "",
      activeCount,
    };
  }

  return {
    iconFile: isLinux
      ? "trayMutedLinux.png"
      : !isMac && isDark
        ? "trayMutedDark.png"
        : "trayMutedTemplate.png",
    isTemplate: isMac,
    title: "",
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

export function formatCompactDuration(durationMs?: number): string {
  if (typeof durationMs !== "number" || !Number.isFinite(durationMs) || durationMs <= 0) {
    return "";
  }
  const totalSeconds = Math.max(1, Math.round(durationMs / 1000));
  if (totalSeconds < 60) return `${totalSeconds}s`;
  const m = Math.floor(totalSeconds / 60);
  const remS = totalSeconds % 60;
  if (m < 60) return remS > 0 ? `${m}m ${remS}s` : `${m}m`;
  const h = Math.floor(m / 60);
  const remM = m % 60;
  return remM > 0 ? `${h}h ${remM}m` : `${h}h`;
}

function resolveTaskFallbackTitle(
  task: TrayActiveTaskSummary,
  copy: DaemonTrayCopy,
): string {
  if (task.title) return task.title;
  switch (task.kind) {
    case "chat":
      return copy.fallbackChatTitle;
    case "doc":
      return copy.fallbackDocTitle;
    case "autopilot":
      return copy.fallbackAutopilotTitle;
    case "quick_create":
      return copy.fallbackQuickCreateTitle;
    default:
      return task.identifier || copy.fallbackAgentTitle;
  }
}

export function formatTrayTaskHeadline(
  task: TrayActiveTaskSummary,
  copy: DaemonTrayCopy,
): string {
  const resolvedTitle = resolveTaskFallbackTitle(task, copy);
  const headline = task.identifier
    ? resolvedTitle.startsWith(task.identifier)
      ? resolvedTitle
      : `${task.identifier} · ${resolvedTitle}`
    : resolvedTitle;
  return headline.length > 44 ? `${headline.slice(0, 43)}…` : headline;
}

export function formatActiveTaskSublabel(
  task: TrayActiveTaskSummary,
  copy: DaemonTrayCopy,
): string {
  const parts: string[] = [task.agentName];
  if (task.provider) parts.push(task.provider);
  if (task.phase === "waiting_local_directory") parts.push(copy.waitingLocalDir);
  return parts.join(" · ");
}

export function formatRecentTaskSublabel(
  task: TrayActiveTaskSummary,
  copy: DaemonTrayCopy,
): string {
  const parts: string[] = [task.agentName];
  if (task.phase === "failed") {
    parts.push(copy.taskFailed);
  } else if (task.phase === "cancelled") {
    parts.push(copy.taskCancelled);
  } else {
    parts.push(copy.taskCompleted);
  }
  const duration = formatCompactDuration(task.durationMs);
  if (duration) parts.push(duration);
  return parts.join(" · ");
}

function sectionHeaderItem(
  label: string,
  platform: NodeJS.Platform,
): MenuItemConstructorOptions {
  return platform === "darwin"
    ? { type: "header", label }
    : { label, enabled: false };
}

export interface BuildDaemonTrayMenuOptions {
  platform?: NodeJS.Platform;
  appName: string;
  locale: string;
  status: DaemonStatus;
  activeTasks: readonly TrayActiveTaskSummary[];
  recentTasks?: readonly TrayActiveTaskSummary[];
  unreadInboxCount?: number;
  updateState: UpdaterDownloadState;
  onFocusApp: () => void;
  onNewIssue: () => void;
  onOpenInbox: () => void;
  onOpenTask: (task: TrayActiveTaskSummary) => void;
  onOpenDaemonLogs: () => void;
  onOpenDaemonSettings: () => void;
  onNewWorkspaceWindow: () => void;
  onStartDaemon: () => void;
  onRestartDaemon: () => void;
  onStopDaemon: (activeCount: number) => void;
  onCheckForUpdates: () => void;
  onInstallUpdate: () => void;
  onQuit: () => void;
}

export function buildDaemonTrayMenuTemplate(
  options: BuildDaemonTrayMenuOptions,
): MenuItemConstructorOptions[] {
  const {
    platform = process.platform,
    appName,
    locale,
    status,
    activeTasks,
    recentTasks = [],
    unreadInboxCount = 0,
    updateState,
    onFocusApp,
    onNewIssue,
    onOpenInbox,
    onOpenTask,
    onOpenDaemonLogs,
    onOpenDaemonSettings,
    onNewWorkspaceWindow,
    onStartDaemon,
    onRestartDaemon,
    onStopDaemon,
    onCheckForUpdates,
    onInstallUpdate,
    onQuit,
  } = options;

  const isMac = platform === "darwin";
  const copy = getDaemonTrayCopy(locale);
  const activeCount = resolveEffectiveActiveCount(status, activeTasks);
  const statusLine = formatDaemonStatusLine(status, activeCount, copy);

  // 1. Status header
  const items: MenuItemConstructorOptions[] = [
    sectionHeaderItem(copy.header(status.deviceName), platform),
    { label: statusLine, enabled: false },
  ];

  if (status.state === "auth_expired") {
    items.push({ label: copy.signInToReconnect, click: () => onFocusApp() });
  }

  // 2. Active tasks + Recent runs submenu
  const hasActiveSection = status.state === "running" && activeCount > 0;
  const visibleRecent = recentTasks.slice(0, MAX_TRAY_RECENT_TASKS);
  if (hasActiveSection || visibleRecent.length > 0) {
    items.push({ type: "separator" });
    if (hasActiveSection) {
      if (activeTasks.length > 0) {
        items.push(sectionHeaderItem(copy.activeTasksHeading, platform));
        const visible = activeTasks.slice(0, MAX_TRAY_ACTIVE_TASKS);
        for (const task of visible) {
          const headline = formatTrayTaskHeadline(task, copy);
          const sublabel = formatActiveTaskSublabel(task, copy);
          items.push({
            label: isMac ? headline : `${headline}  (${sublabel})`,
            ...(isMac ? { sublabel } : {}),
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
            click: () => onOpenDaemonLogs(),
          });
        }
      } else {
        items.push({
          label: copy.activeTasksOpenPrompt(activeCount),
          click: () => onFocusApp(),
        });
      }
    }

    if (visibleRecent.length > 0) {
      items.push({
        label: copy.recentRuns,
        submenu: visibleRecent.map((task) => {
          const headline = formatTrayTaskHeadline(task, copy);
          const sublabel = formatRecentTaskSublabel(task, copy);
          return {
            label: isMac ? headline : `${headline}  (${sublabel})`,
            ...(isMac ? { sublabel } : {}),
            click: () => onOpenTask(task),
          };
        }),
      });
    }
  }

  // 3. Quick shortcuts
  items.push(
    { type: "separator" },
    { label: copy.openMultica, click: () => onFocusApp() },
    { label: copy.newIssue, click: () => onNewIssue() },
  );
  if (status.state !== "auth_expired" && unreadInboxCount > 0) {
    items.push({
      label: copy.inboxUnread(unreadInboxCount),
      click: () => onOpenInbox(),
    });
  }
  items.push({
    label: copy.newWorkspaceWindow,
    click: () => onNewWorkspaceWindow(),
  });

  // 4. Local daemon controls
  items.push(
    { type: "separator" },
    { label: copy.viewDaemonLogs, click: () => onOpenDaemonLogs() },
    { label: copy.daemonSettings, click: () => onOpenDaemonSettings() },
  );
  if (status.externallyManaged) {
    items.push({ label: copy.managedExternally, enabled: false });
  } else if (status.state === "running") {
    items.push(
      { label: copy.restartDaemon, click: () => onRestartDaemon() },
      { label: copy.stopDaemon, click: () => onStopDaemon(activeCount) },
    );
  } else if (
    status.state === "stopped" ||
    status.state === "recovery_paused" ||
    status.state === "cli_not_found"
  ) {
    items.push({ label: copy.startDaemon, click: () => onStartDaemon() });
  } else if (status.state !== "auth_expired") {
    // starting / stopping / installing_cli
    items.push({ label: statusLine, enabled: false });
  }

  // 5. Updates + Quit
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
  onNewIssue: () => void;
  onOpenInbox: () => void;
  onOpenTask: (task: TrayActiveTaskSummary) => void;
  onOpenDaemonLogs: () => void;
  onOpenDaemonSettings: () => void;
  onNewWorkspaceWindow: () => void;
  onStartDaemon: () => void;
  onRestartDaemon: () => void;
  onStopDaemon: (activeCount: number) => void;
  onCheckForUpdates: () => void;
  onInstallUpdate: () => void;
  onQuit: () => void;
}): DaemonTrayController {
  const platform = options.platform ?? process.platform;
  let locale = options.initialLocale;
  let isDark = options.initialIsDark;
  let showTaskCount = options.initialShowTaskCount ?? false;
  let unreadInboxCount = 0;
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

  const initialVisual = resolveTrayVisualState(
    status,
    [],
    platform,
    isDark,
    showTaskCount,
  );
  const tray = new Tray(loadIcon(initialVisual.iconFile, initialVisual.isTemplate));

  if (platform !== "darwin") {
    // Windows/Linux: left-click focuses the main window; right-click opens
    // the native context menu via setContextMenu.
    // On macOS, leaving no custom click listener lets `setContextMenu` bind
    // directly to `NSStatusItem.menu` for native highlight, scrubbing, and
    // zero Dock / activation-policy side effects.
    tray.on("click", () => options.onFocusApp());
  }

  let lastIconKey = `${initialVisual.iconFile}:${initialVisual.isTemplate}`;
  let lastTitle = "";
  let lastTooltip = "";
  let lastMenuSignature = "";

  const computeMenuSignature = (
    activeCount: number,
    activeTasks: readonly TrayActiveTaskSummary[],
    recentTasks: readonly TrayActiveTaskSummary[],
  ): string =>
    JSON.stringify({
      locale: resolveDialogLocale(locale),
      state: status.state,
      deviceName: status.deviceName ?? "",
      externallyManaged: status.externallyManaged === true,
      runtimeCount: status.agents?.length ?? 0,
      activeCount,
      unreadInboxCount,
      updateState:
        updateState.status === "downloaded"
          ? `downloaded:${updateState.version}`
          : updateState.status,
      activeTasks: activeTasks.slice(0, MAX_TRAY_ACTIVE_TASKS).map((t) => [
        t.taskId,
        t.identifier ?? "",
        t.title,
        t.agentName,
        t.provider ?? "",
        t.phase ?? "",
        t.kind ?? "",
        t.workspaceSlug,
        t.path,
      ]),
      recentTasks: recentTasks.slice(0, MAX_TRAY_RECENT_TASKS).map((t) => [
        t.taskId,
        t.identifier ?? "",
        t.title,
        t.agentName,
        t.phase ?? "",
        t.kind ?? "",
        t.durationMs ?? 0,
        t.workspaceSlug,
        t.path,
      ]),
    });

  const refresh = () => {
    if (destroyed || tray.isDestroyed()) return;
    const tasks = resolvedActiveTasks();
    const recentTasks = resolvedRecentTasks();
    const visual = resolveTrayVisualState(
      status,
      tasks,
      platform,
      isDark,
      showTaskCount,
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
    const nextTooltip = copy.tooltip(options.appName, statusLine);
    if (nextTooltip !== lastTooltip) {
      lastTooltip = nextTooltip;
      tray.setToolTip(nextTooltip);
    }

    const menuSignature = computeMenuSignature(
      visual.activeCount,
      tasks,
      recentTasks,
    );
    if (menuSignature !== lastMenuSignature) {
      lastMenuSignature = menuSignature;
      tray.setContextMenu(
        Menu.buildFromTemplate(
          buildDaemonTrayMenuTemplate({
            platform,
            appName: options.appName,
            locale,
            status,
            activeTasks: tasks,
            recentTasks,
            unreadInboxCount,
            updateState,
            onFocusApp: options.onFocusApp,
            onNewIssue: options.onNewIssue,
            onOpenInbox: options.onOpenInbox,
            onOpenTask: options.onOpenTask,
            onOpenDaemonLogs: options.onOpenDaemonLogs,
            onOpenDaemonSettings: options.onOpenDaemonSettings,
            onNewWorkspaceWindow: options.onNewWorkspaceWindow,
            onStartDaemon: options.onStartDaemon,
            onRestartDaemon: options.onRestartDaemon,
            onStopDaemon: options.onStopDaemon,
            onCheckForUpdates: options.onCheckForUpdates,
            onInstallUpdate: options.onInstallUpdate,
            onQuit: options.onQuit,
          }),
        ),
      );
    }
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
    destroy() {
      if (destroyed) return;
      destroyed = true;
      if (!tray.isDestroyed()) {
        tray.destroy();
      }
    },
  };
}
