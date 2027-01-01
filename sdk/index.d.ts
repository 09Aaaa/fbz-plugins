import type { IncomingHttpHeaders, Server } from "node:http";
import type { AddressInfo } from "node:net";

export interface PluginContext<
  TConfig extends Record<string, unknown> = Record<string, unknown>,
  TRequest extends Record<string, unknown> = Record<string, unknown>,
> {
  pluginId: string;
  packageId: string | null;
  hookId: string | number | null;
  hookEvent: string;
  handler: string;
  invocation: string;
  idempotencyKey: string;
  hostBaseUrl: string;
  hostToken: string;
  config: TConfig;
  request: TRequest;
  rawEnvelope: Record<string, unknown>;
  dryRun: boolean;
  readOnly: boolean;
}

export type PluginHandler<
  TConfig extends Record<string, unknown> = Record<string, unknown>,
  TRequest extends Record<string, unknown> = Record<string, unknown>,
  TResult = unknown,
> = (ctx: PluginContext<TConfig, TRequest>) => TResult | Promise<TResult>;

export type PluginDispatchHandler = (
  envelope: Record<string, unknown>,
  ctx: PluginContext,
) => unknown | Promise<unknown>;

export interface PluginServerOptions {
  host?: string;
  port?: number;
  path?: string;
  secret?: string;
  signatureSecret?: string;
  requireSignature?: boolean;
  allowUnauthenticated?: boolean;
  allowNonLoopback?: boolean;
  maxBodyBytes?: number;
  handlers?: Record<string, PluginHandler>;
  handleDispatch?: PluginDispatchHandler;
}

export interface PluginServerInstance {
  server: Server;
  listen(): Promise<AddressInfo | string | null>;
  close(): Promise<void>;
}

export type FilterOp =
  | "eq"
  | "neq"
  | "in"
  | "not_in"
  | "contains"
  | "starts_with"
  | "ends_with"
  | "gt"
  | "gte"
  | "lt"
  | "lte"
  | "exists";

export interface FilterLeafClause {
  field: string;
  op: FilterOp;
  value?: unknown;
}

export type FilterClause =
  | { all: FilterClause[] }
  | { any: FilterClause[] }
  | { not: FilterClause }
  | FilterLeafClause;

export interface UiBlock {
  id: string;
  type: "alert" | "metrics" | "table" | "qr" | "action_button" | "form" | "request_queue" | "resource_source";
  title: string;
  description?: string;
  props: Record<string, unknown>;
}

export interface UiFormOptions {
  menuKey?: string;
  globalOnly?: boolean;
}

export interface UiResourceSourceOptions {
  menuKey?: string;
  description?: string;
}

export function createPluginServer(options?: PluginServerOptions): PluginServerInstance;

export function verifyDispatchSignature(
  secret: string,
  rawBodyBuffer: Buffer | Uint8Array | string,
  headers: IncomingHttpHeaders | Record<string, string | string[] | undefined>,
  maxSkewSeconds?: number,
): boolean;

export function verifyInboundWebhook(
  secret: string,
  rawBodyBuffer: Buffer | Uint8Array | string,
  headers: IncomingHttpHeaders | Record<string, string | string[] | undefined>,
): boolean;

export function verifyOutboundWebhookSignature(
  secret: string,
  rawBodyBuffer: Buffer | Uint8Array | string,
  headers: IncomingHttpHeaders | Record<string, string | string[] | undefined>,
  maxSkewSeconds?: number,
): boolean;

export function hostJson<T = unknown>(
  ctx: Pick<PluginContext, "hostBaseUrl" | "hostToken">,
  path: string,
  init?: RequestInit & { body?: unknown },
): Promise<T>;

export function loadPluginConfig<T extends Record<string, unknown> = Record<string, unknown>>(
  ctx: Pick<PluginContext, "config" | "hostBaseUrl" | "hostToken">,
  defaults?: T,
): Promise<T & Record<string, unknown>>;

export const filter: Readonly<{
  all(...clauses: FilterClause[]): { all: FilterClause[] };
  any(...clauses: FilterClause[]): { any: FilterClause[] };
  not(clause: FilterClause): { not: FilterClause };
  eq(field: string, value: unknown): FilterLeafClause;
  neq(field: string, value: unknown): FilterLeafClause;
  in(field: string, values: unknown[]): FilterLeafClause;
  notIn(field: string, values: unknown[]): FilterLeafClause;
  contains(field: string, value: unknown): FilterLeafClause;
  startsWith(field: string, value: unknown): FilterLeafClause;
  endsWith(field: string, value: unknown): FilterLeafClause;
  gt(field: string, value: unknown): FilterLeafClause;
  gte(field: string, value: unknown): FilterLeafClause;
  lt(field: string, value: unknown): FilterLeafClause;
  lte(field: string, value: unknown): FilterLeafClause;
  exists(field: string, value?: boolean): FilterLeafClause;
}>;

export const uiBlocks: Readonly<{
  alert(id: string, title: string, tone: string, message: string, extra?: Record<string, unknown>): UiBlock;
  metrics(id: string, title: string, items: unknown[], description?: string): UiBlock;
  table(id: string, title: string, columns: unknown[], rows: unknown[], description?: string): UiBlock;
  qr(id: string, title: string, content: string, hint?: string): UiBlock;
  actionButton(id: string, title: string, label: string, actionUrl: string): UiBlock;
  form(id: string, title: string, options?: UiFormOptions): UiBlock;
  requestQueue(id: string, title: string, menuKey: string, actionLabel: string, seasonSubscription?: boolean): UiBlock;
  resourceSource(id: string, title: string, pluginId: string, options?: UiResourceSourceOptions): UiBlock;
  forMenu<T extends UiBlock>(menuKey: string, block: T): T;
}>;
