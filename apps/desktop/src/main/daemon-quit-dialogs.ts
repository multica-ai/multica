import { isIdle, type QuitActivity } from "./daemon-quit";
import type { MessageBoxOptions } from "electron";
import { confirmationButtons } from "./confirm-dialog";
import { type DialogLocale, resolveDialogLocale } from "./dialog-locale";

interface QuitLabels {
  title: string;
  question: string;
  quit: string;
  skip: string;
  background: string;
  stopIdle: string;
  interruptRuns: (count: number) => string;
  mayAffectWork: string;
  cancel: string;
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
    question: "Quit Multica?",
    quit: "Quit",
    skip: "Don’t ask when idle",
    background: "Multica will keep working in the background on this device.",
    stopIdle: "This device will stop accepting work.",
    interruptRuns: (count) => `Quitting will interrupt ${count} ${count === 1 ? "run" : "runs"} on this device.`,
    mayAffectWork: "Quitting may affect work in progress on this device.",
    cancel: "Cancel",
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
    question: "退出 Multica？",
    quit: "退出",
    skip: "空闲时不再询问",
    background: "退出后，本机仍会在后台继续工作。",
    stopIdle: "退出后，本机将停止接收任务。",
    interruptRuns: (count) => `退出会中断本机的 ${count} 次运行。`,
    mayAffectWork: "退出可能影响本机正在进行的工作。",
    cancel: "取消",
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
    question: "結束 Multica？",
    quit: "結束",
    skip: "閒置時不再詢問",
    background: "結束後，本機仍會在背景繼續工作。",
    stopIdle: "結束後，本機將停止接收任務。",
    interruptRuns: (count) => `結束會中斷本機的 ${count} 次執行。`,
    mayAffectWork: "結束可能影響本機正在進行的工作。",
    cancel: "取消",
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
    question: "Multica を終了しますか？",
    quit: "終了",
    skip: "アイドル時は次回から確認しない",
    background: "終了後も、このデバイスではバックグラウンドで作業が続きます。",
    stopIdle: "終了すると、このデバイスはタスクを受け取らなくなります。",
    interruptRuns: (count) => `終了すると、このデバイスの ${count} 件の実行が中断されます。`,
    mayAffectWork: "終了すると、このデバイスで進行中の作業に影響する可能性があります。",
    cancel: "キャンセル",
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
    question: "Multica를 종료할까요?",
    quit: "종료",
    skip: "유휴 상태일 때 다시 묻지 않기",
    background: "종료 후에도 이 기기는 백그라운드에서 계속 작업합니다.",
    stopIdle: "종료하면 이 기기는 더 이상 작업을 받지 않습니다.",
    interruptRuns: (count) => `종료하면 이 기기에서 실행 ${count}개가 중단됩니다.`,
    mayAffectWork: "종료하면 이 기기에서 진행 중인 작업에 영향을 줄 수 있습니다.",
    cancel: "취소",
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
    question: "Quitter Multica ?",
    quit: "Quitter",
    skip: "Ne plus demander en cas d’inactivité",
    background: "Multica continuera de travailler en arrière-plan sur cet appareil.",
    stopIdle: "Cet appareil ne recevra plus de tâches.",
    interruptRuns: (count) =>
      `Quitter interrompra ${count} ${count === 1 ? "exécution" : "exécutions"} sur cet appareil.`,
    mayAffectWork: "Quitter peut affecter le travail en cours sur cet appareil.",
    cancel: "Annuler",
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
    question: "¿Salir de Multica?",
    quit: "Salir",
    skip: "No preguntar cuando no haya actividad",
    background: "Multica seguirá trabajando en segundo plano en este dispositivo.",
    stopIdle: "Este dispositivo dejará de recibir tareas.",
    interruptRuns: (count) =>
      `Al salir, se ${count === 1 ? "interrumpirá 1 ejecución" : `interrumpirán ${count} ejecuciones`} en este dispositivo.`,
    mayAffectWork: "Salir puede afectar al trabajo en curso en este dispositivo.",
    cancel: "Cancelar",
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
    question: "Выйти из Multica?",
    quit: "Выйти",
    skip: "Не спрашивать при простое",
    background: "Multica продолжит работать в фоновом режиме на этом устройстве.",
    stopIdle: "Это устройство перестанет принимать задачи.",
    interruptRuns: (count) => `Выход прервёт активные запуски на этом устройстве: ${count}.`,
    mayAffectWork: "Выход может повлиять на текущую работу на этом устройстве.",
    cancel: "Отмена",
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
    question: "Sair do Multica?",
    quit: "Sair",
    skip: "Não perguntar quando ocioso",
    background: "O Multica continuará trabalhando em segundo plano neste dispositivo.",
    stopIdle: "Este dispositivo deixará de receber tarefas.",
    interruptRuns: (count) =>
      `Sair interromperá ${count} ${count === 1 ? "execução" : "execuções"} neste dispositivo.`,
    mayAffectWork: "Sair pode afetar o trabalho em andamento neste dispositivo.",
    cancel: "Cancelar",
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
  platform?: NodeJS.Platform,
): MessageBoxOptions {
  const copy = labels[resolveDialogLocale(preferredLanguage)];
  const idle = isIdle(activity);
  let detail = copy.background;
  if (stopping) {
    detail = idle ? copy.stopIdle
      : activity.runs ? copy.interruptRuns(activity.runs) : copy.mayAffectWork;
  }
  return {
    type: stopping && !idle ? "warning" : "info",
    title: copy.title,
    message: copy.question,
    ...(activity.absent ? {} : { detail }),
    ...(idle ? { checkboxLabel: copy.skip, checkboxChecked: false } : {}),
    ...confirmationButtons(copy.quit, copy.cancel, platform),
  };
}

export function quitFailureOptions(
  preferredLanguage: string,
  daemonStopped: boolean,
  platform?: NodeJS.Platform,
): MessageBoxOptions {
  const copy = labels[resolveDialogLocale(preferredLanguage)];
  return {
    type: "warning",
    title: copy.failureTitle,
    message: daemonStopped ? copy.daemonStopped : copy.shutdownUnknown,
    detail: daemonStopped ? copy.cancelAfterStop : copy.cancelUnconfirmed,
    ...confirmationButtons(copy.ignoreAndQuit, copy.cancelQuit, platform),
  };
}
