import { isIdle, type QuitActivity } from "./daemon-quit";
import type { MessageBoxOptions } from "electron";
import { type DialogLocale, resolveDialogLocale } from "./dialog-locale";

interface QuitLabels {
  title: string;
  activeRuns: (count: number) => string;
  question: string;
  quit: string;
  skip: string;
  idle: string;
  stopIdle: string;
  keepRuns: string;
  keepEnvs: string;
  releaseEnvs: string;
  unknown: string;
  keepDaemon: string;
  releaseAndQuit: string;
  closeWindows: string;
  interruptRuns: string;
  interruptUnknownRuns: string;
  cancel: string;
  stopAndQuit: string;
  failureTitle: string;
  daemonStopped: string;
  shutdownUnknown: string;
  cancelAfterStop: string;
  cancelUnconfirmed: string;
  cancelQuit: string;
  ignoreAndQuit: string;
}

const labels: Record<DialogLocale, QuitLabels> = {
  en: {
    title: "Quit Multica",
    activeRuns: (count) => `${count} ${count === 1 ? "run is" : "runs are"} active on this device.`,
    question: "Quit Multica?",
    quit: "Quit",
    skip: "Don’t ask when idle",
    idle: "This device is idle. It can still accept work after you quit.",
    stopIdle: "Quitting stops the local daemon.",
    keepRuns: "Local runs will continue in the background.",
    keepEnvs: "Local environments will stay managed.",
    releaseEnvs: "Local services may keep running without supervision until the daemon restarts.",
    unknown: "Couldn’t verify local activity.",
    keepDaemon: "Quitting won’t stop the local daemon.",
    releaseAndQuit: "Stop managing and quit",
    closeWindows: "All Multica windows will close.",
    interruptRuns: "Stopping the daemon now will interrupt active runs.",
    interruptUnknownRuns: "Stopping the daemon may interrupt runs on this device.",
    cancel: "Cancel",
    stopAndQuit: "Stop now and quit",
    failureTitle: "Could not confirm shutdown",
    daemonStopped: "The daemon has stopped, but its runs could not be confirmed to have exited.",
    shutdownUnknown: "Could not confirm whether the daemon and its runs have stopped.",
    cancelAfterStop: "If you cancel, Multica stays open and the daemon remains stopped. Background runs may continue.",
    cancelUnconfirmed: "If you cancel, Multica stays open with automatic daemon restart disabled. Background runs may continue.",
    cancelQuit: "Cancel quit",
    ignoreAndQuit: "Ignore and quit",
  },
  "zh-Hans": {
    title: "退出 Multica",
    activeRuns: (count) => `本机有 ${count} 次运行尚未结束。`,
    question: "退出 Multica？",
    quit: "退出",
    skip: "空闲时不再询问",
    idle: "本机当前空闲。退出后，这台电脑仍可接收新任务。",
    stopIdle: "退出后，本机的守护进程将停止。",
    keepRuns: "退出后，它们会在后台继续。",
    keepEnvs: "本地环境将继续由后台托管。",
    releaseEnvs: "退出后，本地服务可能继续运行，但暂时无法在 Multica 里停止或重启。",
    unknown: "无法确认本机的运行和环境状态。",
    keepDaemon: "退出不会停止本机的守护进程。",
    releaseAndQuit: "停止托管并退出",
    closeWindows: "所有 Multica 窗口都将关闭。",
    interruptRuns: "退出会中断这些运行。",
    interruptUnknownRuns: "停止守护进程可能中断此设备上的运行。",
    cancel: "取消",
    stopAndQuit: "停止并退出",
    failureTitle: "无法确认停止完成",
    daemonStopped: "守护进程已停止，但无法确认其运行进程是否已全部退出。",
    shutdownUnknown: "无法确认守护进程及其运行是否已全部停止。",
    cancelAfterStop: "取消后 Multica 会保持打开，守护进程保持停止。后台运行可能继续执行。",
    cancelUnconfirmed: "取消后 Multica 会保持打开，守护进程不会自动重启。后台运行可能继续执行。",
    cancelQuit: "取消退出",
    ignoreAndQuit: "忽略并退出",
  },
  "zh-Hant": {
    title: "結束 Multica",
    activeRuns: (count) => `此裝置上有 ${count} 次執行尚未結束。`,
    question: "結束 Multica？",
    quit: "結束",
    skip: "閒置時不再詢問",
    idle: "本機目前閒置。結束後仍可接收新任務。",
    stopIdle: "結束後，本機守護進程將停止。",
    keepRuns: "結束後，執行會在背景繼續。",
    keepEnvs: "本機環境將繼續由背景管理。",
    releaseEnvs: "本機服務可能繼續運作，但暫時無法在 Multica 中停止或重新啟動。",
    unknown: "無法確認本機的執行和環境狀態。",
    keepDaemon: "結束不會停止本機守護進程。",
    releaseAndQuit: "停止管理並結束",
    closeWindows: "所有 Multica 視窗都將關閉。",
    interruptRuns: "立即停止守護進程會中斷這些執行。",
    interruptUnknownRuns: "停止守護進程可能中斷此裝置上的執行。",
    cancel: "取消",
    stopAndQuit: "立即停止並結束",
    failureTitle: "無法確認停止完成",
    daemonStopped: "守護進程已停止，但無法確認其執行程序是否已全部結束。",
    shutdownUnknown: "無法確認守護進程及其執行是否已全部停止。",
    cancelAfterStop: "取消後 Multica 會保持開啟，守護進程保持停止。背景執行可能繼續進行。",
    cancelUnconfirmed: "取消後 Multica 會保持開啟，守護進程不會自動重新啟動。背景執行可能繼續進行。",
    cancelQuit: "取消結束",
    ignoreAndQuit: "忽略並結束",
  },
  ja: {
    title: "Multica を終了",
    activeRuns: (count) => `このデバイスで ${count} 件の実行が進行中です。`,
    question: "Multica を終了しますか？",
    quit: "終了",
    skip: "アイドル時は次回から確認しない",
    idle: "現在は待機中です。終了後もこの端末は新しいタスクを受け取れます。",
    stopIdle: "終了するとローカルデーモンが停止します。",
    keepRuns: "終了後もバックグラウンドで実行を続けます。",
    keepEnvs: "ローカル環境の管理は継続します。",
    releaseEnvs: "ローカルサービスは動き続ける場合がありますが、デーモンが再起動するまで管理できません。",
    unknown: "ローカルの実行と環境の状態を確認できません。",
    keepDaemon: "終了してもローカルデーモンは停止しません。",
    releaseAndQuit: "管理を停止して終了",
    closeWindows: "Multica のすべてのウィンドウが閉じます。",
    interruptRuns: "今すぐデーモンを停止すると、これらの実行は中断されます。",
    interruptUnknownRuns: "デーモンを停止すると、このデバイスでの実行が中断される可能性があります。",
    cancel: "キャンセル",
    stopAndQuit: "今すぐ停止して終了",
    failureTitle: "停止を確認できませんでした",
    daemonStopped: "デーモンは停止しましたが、実行プロセスがすべて終了したか確認できませんでした。",
    shutdownUnknown: "デーモンと実行プロセスがすべて停止したか確認できませんでした。",
    cancelAfterStop: "キャンセルすると Multica は開いたままとなり、デーモンは停止したままです。バックグラウンドの実行が続く可能性があります。",
    cancelUnconfirmed: "キャンセルすると Multica は開いたままとなり、デーモンの自動再起動は無効のままです。バックグラウンドの実行が続く可能性があります。",
    cancelQuit: "終了をキャンセル",
    ignoreAndQuit: "無視して終了",
  },
  ko: {
    title: "Multica 종료",
    activeRuns: (count) => `이 기기에서 ${count}개의 실행이 진행 중입니다.`,
    question: "Multica를 종료할까요?",
    quit: "종료",
    skip: "유휴 상태일 때 다시 묻지 않기",
    idle: "현재 유휴 상태입니다. 종료 후에도 새 작업을 받을 수 있습니다.",
    stopIdle: "종료하면 로컬 데몬이 중지됩니다.",
    keepRuns: "종료 후에도 백그라운드에서 실행됩니다.",
    keepEnvs: "로컬 환경 관리는 계속됩니다.",
    releaseEnvs: "로컬 서비스는 계속 실행될 수 있지만 데몬을 다시 시작할 때까지 관리할 수 없습니다.",
    unknown: "로컬 실행 및 환경 상태를 확인할 수 없습니다.",
    keepDaemon: "종료해도 로컬 데몬은 중지되지 않습니다.",
    releaseAndQuit: "관리 중지 후 종료",
    closeWindows: "Multica 창이 모두 닫힙니다.",
    interruptRuns: "지금 데몬을 중지하면 이 실행들이 중단됩니다.",
    interruptUnknownRuns: "데몬을 중지하면 이 기기의 실행이 중단될 수 있습니다.",
    cancel: "취소",
    stopAndQuit: "지금 중지하고 종료",
    failureTitle: "중지 완료를 확인할 수 없음",
    daemonStopped: "데몬은 중지되었지만 실행 프로세스가 모두 종료되었는지 확인할 수 없습니다.",
    shutdownUnknown: "데몬과 실행 프로세스가 모두 중지되었는지 확인할 수 없습니다.",
    cancelAfterStop: "취소하면 Multica는 열린 상태로 유지되고 데몬은 중지된 상태로 유지됩니다. 백그라운드 실행은 계속될 수 있습니다.",
    cancelUnconfirmed: "취소하면 Multica는 열린 상태로 유지되고 데몬은 자동으로 다시 시작되지 않습니다. 백그라운드 실행은 계속될 수 있습니다.",
    cancelQuit: "종료 취소",
    ignoreAndQuit: "무시하고 종료",
  },
  fr: {
    title: "Quitter Multica",
    activeRuns: (count) =>
      count === 1
        ? "1 exécution est en cours sur cet appareil."
        : `${count} exécutions sont en cours sur cet appareil.`,
    question: "Quitter Multica ?",
    quit: "Quitter",
    skip: "Ne plus demander en cas d’inactivité",
    idle: "Cet appareil est inactif. Il pourra encore recevoir des tâches après la fermeture.",
    stopIdle: "Quitter arrêtera le démon local.",
    keepRuns: "Les exécutions continueront en arrière-plan.",
    keepEnvs: "La gestion des environnements locaux continuera.",
    releaseEnvs: "Les services locaux peuvent continuer sans supervision jusqu’au redémarrage du démon.",
    unknown: "Impossible de vérifier l’activité locale.",
    keepDaemon: "Le démon local ne sera pas arrêté.",
    releaseAndQuit: "Arrêter la gestion et quitter",
    closeWindows: "Toutes les fenêtres de Multica seront fermées.",
    interruptRuns: "L'arrêt immédiat du démon interrompra les exécutions en cours.",
    interruptUnknownRuns: "L'arrêt du démon peut interrompre des exécutions sur cet appareil.",
    cancel: "Annuler",
    stopAndQuit: "Arrêter et quitter",
    failureTitle: "Impossible de confirmer l'arrêt",
    daemonStopped: "Le démon s'est arrêté, mais la fin de toutes ses exécutions n'a pas pu être confirmée.",
    shutdownUnknown: "Impossible de confirmer que le démon et ses exécutions se sont arrêtés.",
    cancelAfterStop: "Si vous annulez, Multica reste ouvert et le démon reste arrêté. Les exécutions en arrière-plan peuvent continuer.",
    cancelUnconfirmed: "Si vous annulez, Multica reste ouvert avec le redémarrage automatique du démon désactivé. Les exécutions en arrière-plan peuvent continuer.",
    cancelQuit: "Annuler la fermeture",
    ignoreAndQuit: "Ignorer et quitter",
  },
  es: {
    title: "Salir de Multica",
    activeRuns: (count) =>
      count === 1
        ? "Hay 1 ejecución activa en este dispositivo."
        : `Hay ${count} ejecuciones activas en este dispositivo.`,
    question: "¿Salir de Multica?",
    quit: "Salir",
    skip: "No preguntar cuando no haya actividad",
    idle: "Este dispositivo está inactivo. Podrá seguir recibiendo tareas al salir.",
    stopIdle: "Al salir, se detendrá el daemon local.",
    keepRuns: "Las ejecuciones continuarán en segundo plano.",
    keepEnvs: "Se seguirán gestionando los entornos locales.",
    releaseEnvs: "Los servicios locales pueden seguir funcionando sin supervisión hasta que se reinicie el daemon.",
    unknown: "No se pudo comprobar la actividad local.",
    keepDaemon: "El daemon local no se detendrá al salir.",
    releaseAndQuit: "Dejar de gestionar y salir",
    closeWindows: "Se cerrarán todas las ventanas de Multica.",
    interruptRuns: "Detener el daemon ahora interrumpirá las ejecuciones activas.",
    interruptUnknownRuns: "Detener el daemon puede interrumpir ejecuciones en este dispositivo.",
    cancel: "Cancelar",
    stopAndQuit: "Detener ahora y salir",
    failureTitle: "No se pudo confirmar el cierre",
    daemonStopped: "El daemon se detuvo, pero no se pudo confirmar que todas sus ejecuciones hayan finalizado.",
    shutdownUnknown: "No se pudo confirmar si el daemon y sus ejecuciones se detuvieron.",
    cancelAfterStop: "Si cancelas, Multica permanece abierto y el daemon detenido. Las ejecuciones en segundo plano pueden continuar.",
    cancelUnconfirmed: "Si cancelas, Multica permanece abierto con el reinicio automático del daemon desactivado. Las ejecuciones en segundo plano pueden continuar.",
    cancelQuit: "Cancelar salida",
    ignoreAndQuit: "Ignorar y salir",
  },
  ru: {
    title: "Выйти из Multica",
    activeRuns: (count) => `На этом устройстве активно запусков: ${count}.`,
    question: "Выйти из Multica?",
    quit: "Выйти",
    skip: "Не спрашивать при простое",
    idle: "Устройство простаивает. После выхода оно сможет принимать новые задачи.",
    stopIdle: "При выходе локальный демон остановится.",
    keepRuns: "Запуски продолжатся в фоновом режиме.",
    keepEnvs: "Управление локальными окружениями продолжится.",
    releaseEnvs: "Локальные службы могут продолжить работу без управления до перезапуска демона.",
    unknown: "Не удалось проверить локальную активность.",
    keepDaemon: "Локальный демон не остановится при выходе.",
    releaseAndQuit: "Прекратить управление и выйти",
    closeWindows: "Все окна Multica будут закрыты.",
    interruptRuns: "Остановка демона сейчас прервёт активные запуски.",
    interruptUnknownRuns: "Остановка демона может прервать запуски на этом устройстве.",
    cancel: "Отмена",
    stopAndQuit: "Остановить и выйти",
    failureTitle: "Не удалось подтвердить остановку",
    daemonStopped: "Демон остановлен, но не удалось подтвердить завершение всех запусков.",
    shutdownUnknown: "Не удалось подтвердить, что демон и его запуски остановлены.",
    cancelAfterStop: "При отмене Multica останется открытым, а демон — остановленным. Фоновые запуски могут продолжиться.",
    cancelUnconfirmed: "При отмене Multica останется открытым с отключённым автозапуском демона. Фоновые запуски могут продолжиться.",
    cancelQuit: "Отменить выход",
    ignoreAndQuit: "Игнорировать и выйти",
  },
  "pt-BR": {
    title: "Sair do Multica",
    activeRuns: (count) =>
      count === 1
        ? "Há 1 execução ativa neste dispositivo."
        : `Há ${count} execuções ativas neste dispositivo.`,
    question: "Sair do Multica?",
    quit: "Sair",
    skip: "Não perguntar quando ocioso",
    idle: "Este dispositivo está ocioso. Ele ainda poderá receber tarefas após a saída.",
    stopIdle: "Sair interromperá o daemon local.",
    keepRuns: "As execuções continuarão em segundo plano.",
    keepEnvs: "Os ambientes locais continuarão sendo gerenciados.",
    releaseEnvs: "Os serviços locais podem continuar sem supervisão até o daemon reiniciar.",
    unknown: "Não foi possível verificar a atividade local.",
    keepDaemon: "O daemon local não será interrompido ao sair.",
    releaseAndQuit: "Parar de gerenciar e sair",
    closeWindows: "Todas as janelas do Multica serão fechadas.",
    interruptRuns: "Parar o daemon agora interromperá as execuções ativas.",
    interruptUnknownRuns: "Parar o daemon pode interromper execuções neste dispositivo.",
    cancel: "Cancelar",
    stopAndQuit: "Parar agora e sair",
    failureTitle: "Não foi possível confirmar o encerramento",
    daemonStopped: "O daemon foi parado, mas não foi possível confirmar se todas as execuções terminaram.",
    shutdownUnknown: "Não foi possível confirmar se o daemon e suas execuções pararam.",
    cancelAfterStop: "Se você cancelar, o Multica continua aberto e o daemon permanece parado. Execuções em segundo plano podem continuar.",
    cancelUnconfirmed: "Se você cancelar, o Multica continua aberto com o reinício automático do daemon desativado. Execuções em segundo plano podem continuar.",
    cancelQuit: "Cancelar saída",
    ignoreAndQuit: "Ignorar e sair",
  },
};

export function quitConfirmationOptions(
  preferredLanguage: string,
  activity: QuitActivity,
  stopping: boolean,
): MessageBoxOptions {
  const copy = labels[resolveDialogLocale(preferredLanguage)];
  const { runs, environments, absent } = activity;
  const idle = isIdle(activity);
  const details: string[] = [];
  if (absent) details.push(copy.closeWindows);
  else if (idle) details.push(stopping ? copy.stopIdle : copy.idle);
  else {
    if (runs) details.push(copy.activeRuns(runs), stopping ? copy.interruptRuns : copy.keepRuns);
    if (environments) details.push(stopping ? copy.releaseEnvs : copy.keepEnvs);
    if (!runs && !environments) details.push(copy.unknown, stopping ? copy.interruptUnknownRuns : copy.keepDaemon);
    else if (runs == null && stopping) details.push(copy.interruptUnknownRuns);
  }
  const action = stopping && !absent
    ? runs === 0 && environments ? copy.releaseAndQuit : copy.stopAndQuit
    : copy.quit;
  return {
    type: stopping && !idle ? "warning" : "info",
    title: copy.title,
    message: copy.question,
    detail: details.join(" "),
    ...(idle ? { checkboxLabel: copy.skip, checkboxChecked: false } : {}),
    buttons: [copy.cancel, action],
    defaultId: 0,
    cancelId: 0,
    noLink: true,
  };
}

export function quitFailureOptions(
  preferredLanguage: string,
  daemonStopped: boolean,
): MessageBoxOptions {
  const copy = labels[resolveDialogLocale(preferredLanguage)];
  return {
    type: "warning",
    title: copy.failureTitle,
    message: daemonStopped ? copy.daemonStopped : copy.shutdownUnknown,
    detail: daemonStopped ? copy.cancelAfterStop : copy.cancelUnconfirmed,
    buttons: [copy.cancelQuit, copy.ignoreAndQuit],
    defaultId: 0,
    cancelId: 0,
    noLink: true,
  };
}
