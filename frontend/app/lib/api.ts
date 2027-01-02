import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { QueryClient } from "@tanstack/react-query";

import {
  ConnectionsNeededSchema,
  LargeReadsSchema,
  type LargeReads,
} from "~/gen/dbselect/v1/across_pb";
import { ApprovalService } from "~/gen/dbselect/v1/approval_service_pb";
import {
  ChartService,
  ChartUnclaimedSchema,
  type ChartUnclaimed,
} from "~/gen/dbselect/v1/chart_service_pb";
import { ConfigService } from "~/gen/dbselect/v1/config_service_pb";
import { DashboardService } from "~/gen/dbselect/v1/dashboard_service_pb";
import { DatabaseListService } from "~/gen/dbselect/v1/database_list_service_pb";
import { DebugService } from "~/gen/dbselect/v1/debug_pb";
import {
  DbSelectService,
  ParquetRefusalSchema,
  ParametersNeededSchema,
  WritesNeedConfirmingSchema,
  type ParametersNeeded,
  type ParquetRefusal,
  type WritesNeedConfirming,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import { FolderService } from "~/gen/dbselect/v1/folder_service_pb";
import { LicenseService } from "~/gen/dbselect/v1/license_service_pb";
import { ReportingService } from "~/gen/dbselect/v1/reporting_service_pb";
import { QueryErrorSchema, type QueryError } from "~/gen/dbselect/v1/result_pb";
import { SavedQueryService } from "~/gen/dbselect/v1/saved_query_service_pb";
import { SnippetService } from "~/gen/dbselect/v1/snippet_service_pb";
import { UpdateService } from "~/gen/dbselect/v1/update_service_pb";

// The session rides an HttpOnly same-origin cookie, so the transport needs no auth plumbing.
const transport = createConnectTransport({ baseUrl: "/", useHttpGet: true });

export const client = createClient(DbSelectService, transport);

export const licenseClient = createClient(LicenseService, transport);

export const configClient = createClient(ConfigService, transport);

export const chartClient = createClient(ChartService, transport);

export const dashboardClient = createClient(DashboardService, transport);

export const savedQueryClient = createClient(SavedQueryService, transport);

export const databaseListClient = createClient(DatabaseListService, transport);

export const folderClient = createClient(FolderService, transport);

export const snippetClient = createClient(SnippetService, transport);

export const reportingClient = createClient(ReportingService, transport);

export const updateClient = createClient(UpdateService, transport);

export const approvalClient = createClient(ApprovalService, transport);

export const debugClient = createClient(DebugService, transport);

export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      retry: false,
      staleTime: 30_000,
    },
  },
});

export function errorMessage(error: unknown): string {
  if (error instanceof ConnectError) {
    return error.rawMessage;
  }
  if (error instanceof Error) {
    return error.message;
  }
  return String(error);
}

/** tookSomething reports a change that dropped something, and could not put it back. */
export function tookSomething(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.DataLoss;
}

/**
 * unheard reports a change that may have been made though it failed: the database did not answer its commit, which the
 * server says by Unknown, or no answer of the server's own came, as from a proxy that gave up.
 */
export function unheard(error: unknown): boolean {
  return (
    !(error instanceof ConnectError) ||
    error.code === Code.Unknown ||
    (error.code === Code.Unavailable && /^HTTP \d+$/.test(error.rawMessage))
  );
}

/** unchangedTitle heads the error of a change that is made whole or not at all. where is " in" a place, or nothing. */
export function unchangedTitle(error: unknown, where = ""): string {
  return unheard(error)
    ? `Whether anything was changed${where} is not known`
    : `Nothing was changed${where}`;
}

/** stoppedTitle heads the error that a change of several steps stopped at: how many of them stay is done. */
export function stoppedTitle(error: unknown, done: string, next = "The next"): string {
  return `${done}. ${next} was ${unheard(error) ? "not answered" : "refused"}`;
}

/** alteredTitle heads the error of a change to name, by what of it stays. where is as unchangedTitle has it. */
export function alteredTitle(error: unknown, name: string, where = ""): string {
  if (tookSomething(error)) {
    return `${name} may be without something that a change dropped`;
  }
  if ((queryErrorOf(error)?.applied ?? 0) > 0) {
    return stoppedTitle(error, `${name} was changed in part`, "The next statement");
  }
  return unchangedTitle(error, where);
}

/** queryErrorOf returns the database's structured error when the server attached one. */
export function queryErrorOf(error: unknown): QueryError | undefined {
  if (!(error instanceof ConnectError)) {
    return undefined;
  }
  return error.findDetails(QueryErrorSchema)[0];
}

/** parquetRefusalOf returns what is wrong with a Parquet file when that is what the server refused. */
export function parquetRefusalOf(error: unknown): ParquetRefusal | undefined {
  return error instanceof ConnectError ? error.findDetails(ParquetRefusalSchema)[0] : undefined;
}

/**
 * writesToConfirm are the statements a run was refused over: each one that may write, on a connection that confirms
 * writes, and each UPDATE or DELETE with no WHERE. Undefined is any other failure.
 */
export function writesToConfirm(error: unknown): WritesNeedConfirming | undefined {
  if (!(error instanceof ConnectError)) {
    return undefined;
  }
  return error.findDetails(WritesNeedConfirmingSchema)[0];
}

/** chartUnclaimed says a chart's run failed for want of its customer's word that the statement is theirs. */
export function chartUnclaimed(error: unknown): ChartUnclaimed | undefined {
  return error instanceof ConnectError ? error.findDetails(ChartUnclaimedSchema)[0] : undefined;
}

/** parametersNeeded are the parameters a run was refused over, by name. Undefined is any other failure. */
export function parametersNeeded(error: unknown): ParametersNeeded | undefined {
  return error instanceof ConnectError ? error.findDetails(ParametersNeededSchema)[0] : undefined;
}

/**
 * largeReadsOf is the table a query across connections was refused over: one of so many rows, held whole, that the
 * customer is asked first. Undefined is any other failure.
 */
export function largeReadsOf(error: unknown): LargeReads | undefined {
  return error instanceof ConnectError ? error.findDetails(LargeReadsSchema)[0] : undefined;
}

/** connectionsNeeded are the saved connections a query across connections names that are not open, or undefined. */
export function connectionsNeeded(error: unknown): string[] | undefined {
  return error instanceof ConnectError
    ? error.findDetails(ConnectionsNeededSchema)[0]?.savedNames
    : undefined;
}
