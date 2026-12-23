import {
  focusManager,
  hashKey,
  InfiniteQueryObserver,
  QueryObserver,
  type QueryClient,
  type QueryObserverOptions,
} from "@tanstack/react-query";
import {
  chatKeys,
  chatMessagesPageOptions,
  chatTailTaskIds,
  chatWakeupsOptions,
  pendingChatTaskOptions,
  taskMessagesOptions,
} from "./queries";

/** Chats loaded at the same time. Each one fans out to a handful of requests. */
export const WARM_CONCURRENCY = 2;
/** A turn sends several events within moments of each other; one refresh covers them. */
export const WARM_REFRESH_DELAY_MS = 1_000;
/** Longest a warm-up waits for the browser to be idle. */
const WARM_IDLE_TIMEOUT_MS = 400;

interface HeldQuery {
  hash: string;
  setEnabled: (enabled: boolean) => void;
  release: () => void;
}

interface WarmSession {
  id: string;
  /** Session queries by hash: messages, pending turn, wakeups, app requests. */
  queries: Map<string, HeldQuery>;
  /** Timelines of the running turn and the newest replies, by task id. */
  timelines: Map<string, HeldQuery>;
  loading: boolean;
  /** Earliest time this session may refresh; null while nothing is stale. */
  dueAt: number | null;
}

export interface ChatSessionWarmerOptions {
  /** Extra per-session queries to keep warm with the conversation. */
  extraQueries?: (sessionId: string) => QueryObserverOptions<any, any, any, any, any>[];
}

/**
 * Keeps a set of unopened chats loaded and current, so opening one renders from
 * cache.
 *
 * Every query of a warm chat is held by a DISABLED observer. That keeps the
 * entry from being garbage-collected, and with it everything the realtime layer
 * writes straight into the cache, but it makes an invalidation only mark the
 * entry stale. Stale chats go through a small queue: a session's observers are
 * enabled for as long as its refresh takes, which leaves fetching, cancelling
 * and de-duplicating to React Query, and then disabled again. So ten warm chats
 * never turn one reconnect into ten chats' worth of simultaneous requests.
 *
 * It only reads. Nothing here marks a chat read or touches the selection.
 */
export class ChatSessionWarmer {
  private readonly sessions = new Map<string, WarmSession>();
  private readonly owners = new Map<string, WarmSession>();
  private order: readonly string[] = [];
  private openHash: string | null = null;
  private timer: ReturnType<typeof setTimeout> | null = null;
  private idleHandle: number | null = null;
  private readonly unsubscribe: Array<() => void>;

  constructor(
    private readonly qc: QueryClient,
    private readonly options: ChatSessionWarmerOptions = {},
  ) {
    this.unsubscribe = [
      qc.getQueryCache().subscribe((event) => {
        if (event.type !== "updated") return;
        const hash = event.query.queryHash;
        if (hash === this.openHash) return this.schedule(0);
        const session = this.owners.get(hash);
        if (!session) return;
        if (!session.loading) {
          if (event.action.type === "invalidate") {
            session.dueAt ??= Date.now() + WARM_REFRESH_DELAY_MS;
          } else if (!session.queries.has(hash)) {
            // A streamed batch on a running turn's timeline: already in the cache.
            return;
          }
        }
        this.schedule(0);
      }),
      focusManager.subscribe((visible) => {
        if (visible) this.refreshStale();
      }),
    ];
  }

  /**
   * Warm exactly `sessionIds`, most likely next first, and let go of the rest.
   * Nothing starts before `openSessionId` has its own messages.
   */
  setSessions(sessionIds: readonly string[], openSessionId: string | null): void {
    this.order = sessionIds;
    this.openHash = openSessionId ? hashKey(chatKeys.messagesPage(openSessionId)) : null;
    const wanted = new Set(sessionIds);
    for (const session of [...this.sessions.values()]) {
      if (!wanted.has(session.id)) this.release(session);
    }
    for (const id of sessionIds) {
      if (!this.sessions.has(id)) this.hold(id);
    }
    this.schedule(0);
  }

  /**
   * Queue every warm chat that has something stale or missing. For moments that
   * leave no trace in the cache: a query that already failed or was already
   * stale does not report being invalidated again.
   */
  refreshStale(): void {
    for (const session of this.sessions.values()) {
      if (!session.loading && this.isStale(session)) session.dueAt ??= Date.now();
    }
    this.schedule(0);
  }

  destroy(): void {
    for (const off of this.unsubscribe) off();
    for (const session of [...this.sessions.values()]) this.release(session);
    if (this.timer) clearTimeout(this.timer);
    if (this.idleHandle !== null) window.cancelIdleCallback(this.idleHandle);
    this.timer = null;
    this.idleHandle = null;
  }

  private hold(id: string): void {
    const session: WarmSession = {
      id,
      queries: new Map(),
      timelines: new Map(),
      loading: false,
      dueAt: null,
    };
    const add = (query: HeldQuery) => session.queries.set(query.hash, query);
    const messages = new InfiniteQueryObserver(this.qc, {
      ...chatMessagesPageOptions(id),
      enabled: false,
    });
    add(this.held(session, hashKey(chatKeys.messagesPage(id)), messages, (enabled) =>
      messages.setOptions({ ...chatMessagesPageOptions(id), enabled }),
    ));
    for (const options of [
      pendingChatTaskOptions(id),
      chatWakeupsOptions(id),
      ...(this.options.extraQueries?.(id) ?? []),
    ]) {
      add(this.observe(session, options as QueryObserverOptions<any, any, any, any, any>));
    }
    this.sessions.set(id, session);
    this.syncTimelines(session);
    if (this.isStale(session)) session.dueAt = Date.now();
  }

  private observe(
    session: WarmSession,
    options: QueryObserverOptions<any, any, any, any, any>,
  ): HeldQuery {
    const observer = new QueryObserver(this.qc, { ...options, enabled: session.loading });
    return this.held(session, hashKey(options.queryKey!), observer, (enabled) =>
      observer.setOptions({ ...options, enabled }),
    );
  }

  private held(
    session: WarmSession,
    hash: string,
    observer: { subscribe: (listener: () => void) => () => void },
    setEnabled: (enabled: boolean) => void,
  ): HeldQuery {
    // An observer only counts as one, and only fetches, while subscribed.
    const off = observer.subscribe(() => {});
    this.owners.set(hash, session);
    return {
      hash,
      setEnabled,
      release: () => {
        off();
        if (this.owners.get(hash) === session) this.owners.delete(hash);
      },
    };
  }

  private release(session: WarmSession): void {
    for (const query of session.queries.values()) query.release();
    for (const query of session.timelines.values()) query.release();
    this.sessions.delete(session.id);
  }

  /**
   * Follow the running turn, whose streamed frames are only kept while its
   * timeline is in the cache, and the newest replies.
   */
  private syncTimelines(session: WarmSession): void {
    const wanted = new Set(chatTailTaskIds(this.qc, session.id));
    for (const [taskId, query] of session.timelines) {
      if (wanted.has(taskId)) continue;
      query.release();
      session.timelines.delete(taskId);
    }
    for (const taskId of wanted) {
      if (session.timelines.has(taskId)) continue;
      session.timelines.set(taskId, this.observe(session, taskMessagesOptions(taskId)));
      if (!session.loading && this.isStale(session)) session.dueAt ??= Date.now();
    }
  }

  private heldQueries(session: WarmSession) {
    return [...session.queries.values(), ...session.timelines.values()];
  }

  private isStale(session: WarmSession): boolean {
    const cache = this.qc.getQueryCache();
    return this.heldQueries(session).some(({ hash }) => {
      const state = cache.get(hash)?.state;
      return !state || state.data === undefined || state.isInvalidated;
    });
  }

  private isFetching(session: WarmSession): boolean {
    const cache = this.qc.getQueryCache();
    return this.heldQueries(session).some(({ hash }) => {
      const state = cache.get(hash)?.state;
      return !!state && state.fetchStatus !== "idle";
    });
  }

  private openChatIsLoading(): boolean {
    if (!this.openHash) return false;
    const state = this.qc.getQueryCache().get(this.openHash)?.state;
    return !!state && state.status === "pending" && state.fetchStatus !== "idle";
  }

  /** Coalesces cache events; never acts inside the dispatch that reported them. */
  private schedule(delay: number): void {
    if (this.timer) {
      if (delay > 0) return;
      clearTimeout(this.timer);
    }
    this.timer = setTimeout(() => {
      this.timer = null;
      this.run();
    }, delay);
  }

  private run(): void {
    let active = 0;
    for (const session of this.sessions.values()) {
      this.syncTimelines(session);
      if (!session.loading) continue;
      if (this.isFetching(session)) active++;
      else this.finish(session);
    }
    const now = Date.now();
    const waiting = this.order
      .map((id) => this.sessions.get(id))
      .filter((s): s is WarmSession => !!s && !s.loading && s.dueAt !== null);
    if (waiting.length === 0 || active >= WARM_CONCURRENCY) return;
    if (!focusManager.isFocused() || this.openChatIsLoading()) return;
    if (waiting.some((s) => s.dueAt! <= now)) this.startWhenIdle();
    else this.schedule(Math.min(...waiting.map((s) => s.dueAt!)) - now);
  }

  private startWhenIdle(): void {
    if (typeof window === "undefined" || typeof window.requestIdleCallback !== "function") {
      this.startNext();
      return;
    }
    if (this.idleHandle !== null) return;
    this.idleHandle = window.requestIdleCallback(
      () => {
        this.idleHandle = null;
        this.startNext();
      },
      { timeout: WARM_IDLE_TIMEOUT_MS },
    );
  }

  private startNext(): void {
    if (!focusManager.isFocused() || this.openChatIsLoading()) return;
    const now = Date.now();
    let free = WARM_CONCURRENCY - [...this.sessions.values()].filter((s) => s.loading).length;
    for (const id of this.order) {
      if (free <= 0) break;
      const session = this.sessions.get(id);
      if (!session || session.loading || session.dueAt === null || session.dueAt > now) continue;
      session.dueAt = null;
      if (!this.isStale(session)) continue;
      session.loading = true;
      free--;
      for (const query of this.heldQueries(session)) query.setEnabled(true);
    }
    this.schedule(0);
  }

  private finish(session: WarmSession): void {
    session.loading = false;
    for (const query of this.heldQueries(session)) query.setEnabled(false);
  }
}
