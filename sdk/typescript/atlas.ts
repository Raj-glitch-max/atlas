/**
 * Atlas TypeScript SDK — a zero-dependency client for the Atlas Server.
 *
 * Atlas issues and verifies offline-verifiable, attenuable delegation tokens
 * bound to SPIFFE workload identity. This client talks to `cmd/atlas-server`
 * over HTTP using only the platform `fetch` (Node 18+, Deno, Bun, browsers).
 *
 * ```ts
 * import { AtlasClient } from "./atlas.ts";
 *
 * const atlas = new AtlasClient("http://127.0.0.1:8087");
 * const grant = await atlas.issue({
 *   principal: "spiffe://domain-a.test/workload/payments-api",
 *   delegate:  "spiffe://domain-b.test/agent/booking-worker",
 *   scope:     ["read:orders", "write:audit"],
 *   ttlSeconds: 3600,
 * });
 * const result = await atlas.verify(grant.record);
 * console.log(result.decision); // "accept"
 *
 * await atlas.revoke(grant.instance);
 * (await atlas.verify(grant.record)).decision; // "reject"
 * ```
 *
 * The API surface mirrors the Python SDK (`sdk/python/atlas.py`) one-for-one.
 */

/** A verification verdict. Deterministic: reconstructable from the record + trace. */
export type Decision = "accept" | "reject" | "inconclusive";
export const Decision = {
  Accept: "accept",
  Reject: "reject",
  Inconclusive: "inconclusive",
} as const;

/** Raised when the server returns an error or is unreachable. */
export class AtlasError extends Error {
  status: number;
  constructor(message: string, status = 0) {
    super(message);
    this.name = "AtlasError";
    this.status = status;
  }
}

export interface Grant {
  record: string;
  instance: string;
  principal: string;
  delegate: string;
  scope: string[];
  issuedAt: string;
  expiresAt: string;
}

export interface TraceEntry {
  check: string;
  outcome: string;
  cause: string;
  detail?: string;
}

export interface VerifyResult {
  decision: Decision;
  accept: boolean;
  causes: string[];
  latencyMicros: number;
  trace: TraceEntry[];
}

export interface IssueParams {
  principal: string;
  delegate: string;
  scope: string[];
  ttlSeconds?: number;
}

export interface Delegation {
  instance: string;
  principal: string;
  delegate: string;
  scope: string[];
  issuedAt: string;
  expiresAt: string;
  revoked: boolean;
}

export interface AuditEvent {
  time: string;
  type: string;
  principal?: string;
  delegate?: string;
  instance?: string;
  decision?: string;
  detail?: string;
}

export interface GraphNode {
  id: string;
}

export interface GraphEdge {
  from: string;
  to: string;
  instance: string;
  scope: string[];
  revoked: boolean;
}

export interface Graph {
  nodes: GraphNode[];
  edges: GraphEdge[];
}

export interface StatsSummary {
  issued: number;
  revoked: number;
  verified: number;
  accept: number;
  reject: number;
  inconclusive: number;
  delegations: number;
  snapshotAgeSecond: number;
  trustDomain: string;
  revocationR: string;
}

export interface TrustBundle {
  version: number;
  trustDomain: string;
  keys: Record<string, string>;
  revocation: {
    listId: string;
    asOf: string;
    revoked: string[];
    sig: string;
  };
  exportedAt: string;
}

export interface ActivitySummary {
  issuedToday: number;
  verifiedToday: number;
  revokedToday: number;
  issuedLastHour: number;
  verifiedLastHour: number;
  revocationsLastHour: number;
  liveSessions: number;
  trustDomain: string;
  asOf: string;
}

export interface SessionInfo {
  session: string;
  header: string;
  idleTTLSecond: number;
  note: string;
}

export interface AtlasClientOptions {
  apiKey?: string;
  /** Optional 32-hex session id sent as X-Atlas-Session for isolated sandbox state. */
  sessionId?: string;
  /** Request timeout in milliseconds (default 8000). */
  timeoutMs?: number;
}

/** A thin, promise-based HTTP client for the Atlas Server. */
export class AtlasClient {
  private base: string;
  private apiKey: string | undefined;
  private sessionId: string | undefined;
  private timeoutMs: number;

  constructor(baseUrl?: string, opts: AtlasClientOptions = {}) {
    const envApi = typeof process !== "undefined" ? process.env.ATLAS_API : undefined;
    const envKey = typeof process !== "undefined" ? process.env.ATLAS_API_KEY : undefined;
    this.base = (baseUrl || envApi || "http://127.0.0.1:8087").replace(/\/+$/, "");
    this.apiKey = opts.apiKey ?? envKey;
    this.sessionId = opts.sessionId;
    this.timeoutMs = opts.timeoutMs ?? 8000;
  }

  // -- core --

  private async call<T>(method: string, path: string, body?: unknown): Promise<T> {
    const headers: Record<string, string> = { "Content-Type": "application/json" };
    if (this.apiKey) headers["Authorization"] = "Bearer " + this.apiKey;
    if (this.sessionId) headers["X-Atlas-Session"] = this.sessionId;

    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), this.timeoutMs);
    let resp: Response;
    try {
      resp = await fetch(this.base + path, {
        method,
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
        signal: ctrl.signal,
      });
    } catch (e) {
      const reason = e instanceof Error ? e.message : String(e);
      throw new AtlasError(`atlas-server unreachable at ${this.base} (${reason})`);
    } finally {
      clearTimeout(timer);
    }

    const raw = await resp.text();
    if (!resp.ok) {
      let msg = raw;
      try {
        msg = (JSON.parse(raw) as { error?: string }).error ?? raw;
      } catch {
        /* non-JSON body: use raw text */
      }
      throw new AtlasError(`${resp.status}: ${msg}`, resp.status);
    }
    return (raw ? JSON.parse(raw) : {}) as T;
  }

  // -- operations (mirror sdk/python/atlas.py) --

  /** True when the server is reachable and healthy; never throws. */
  async health(): Promise<boolean> {
    try {
      const r = await this.call<{ status?: string }>("GET", "/health");
      return r.status === "ok";
    } catch {
      return false;
    }
  }

  /** Orchestrator readiness: true only when a fresh revocation snapshot is held. */
  async ready(): Promise<boolean> {
    try {
      const r = await this.call<{ ready?: boolean }>("GET", "/readyz");
      return r.ready === true;
    } catch {
      return false;
    }
  }

  version(): Promise<Record<string, unknown>> {
    return this.call("GET", "/version");
  }

  issue(params: IssueParams): Promise<Grant> {
    return this.call<Grant>("POST", "/issue", {
      principal: params.principal,
      delegate: params.delegate,
      scope: params.scope,
      ttlSeconds: params.ttlSeconds ?? 3600,
    });
  }

  verify(record: string): Promise<VerifyResult> {
    return this.call<VerifyResult>("POST", "/verify", { record });
  }

  async revoke(instance: string): Promise<void> {
    await this.call("POST", "/revoke", { instance });
  }

  async delegations(filter?: { revoked?: boolean; principal?: string; delegate?: string }): Promise<Delegation[]> {
    const q = new URLSearchParams();
    if (filter?.revoked !== undefined) q.set("revoked", String(filter.revoked));
    if (filter?.principal) q.set("principal", filter.principal);
    if (filter?.delegate) q.set("delegate", filter.delegate);
    const qs = q.toString();
    const r = await this.call<{ delegations?: Delegation[] }>("GET", qs ? `/delegations?${qs}` : "/delegations");
    return r.delegations ?? [];
  }

  delegation(instance: string): Promise<Delegation> {
    return this.call<Delegation>("GET", `/delegations/${encodeURIComponent(instance)}`);
  }

  async audit(limit = 50, eventType?: string): Promise<AuditEvent[]> {
    const q = new URLSearchParams({ limit: String(limit) });
    if (eventType) q.set("type", eventType);
    const r = await this.call<{ events?: AuditEvent[] }>("GET", `/audit?${q.toString()}`);
    return r.events ?? [];
  }

  graph(): Promise<Graph> {
    return this.call<Graph>("GET", "/graph");
  }

  stats(): Promise<StatsSummary> {
    return this.call<StatsSummary>("GET", "/stats");
  }

  bundle(): Promise<TrustBundle> {
    return this.call<TrustBundle>("GET", "/bundle");
  }

  activity(): Promise<ActivitySummary> {
    return this.call<ActivitySummary>("GET", "/activity");
  }

  createSession(): Promise<SessionInfo> {
    return this.call<SessionInfo>("POST", "/session");
  }
}
