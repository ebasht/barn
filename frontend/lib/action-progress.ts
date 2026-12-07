export type StagePhase = "start" | "done" | "error";

export interface StageEvent {
  stage: string;
  phase: StagePhase;
  error?: string;
}

export interface ActionProgressState {
  stages: readonly string[];
  completed: number;
  current: string;
  percent: number;
  error: string | null;
  failed: boolean;
}

export interface DeployProgress {
  completed: number;
  current: string;
  percent: number;
}

export interface SseFrame {
  event: string;
  data: string;
}

export interface SiteProgressInput {
  site_type?: string;
  primary_url?: string;
  docker_network_host?: boolean;
  nginx_ssl_enabled?: boolean;
}

const STEP_LOG = /^step:(\S+) (.*)$/;

export function progressPercent(completed: number, total: number): number {
  if (total <= 0) return 0;
  return Math.round((completed / total) * 100);
}

export function initialActionProgress(stages: readonly string[]): ActionProgressState {
  const list = [...stages];
  return {
    stages: list,
    completed: 0,
    current: list[0] ?? "",
    percent: 0,
    error: null,
    failed: false,
  };
}

export function reduceActionProgress(
  state: ActionProgressState,
  event: StageEvent,
): ActionProgressState {
  if (state.failed) return state;
  if (!state.stages.includes(event.stage)) return state;

  if (event.phase === "start") {
    return { ...state, current: event.stage };
  }

  if (event.phase === "done") {
    const index = state.stages.indexOf(event.stage);
    const completed = index + 1;
    return {
      ...state,
      completed,
      percent: progressPercent(completed, state.stages.length),
    };
  }

  if (event.phase === "error") {
    return {
      ...state,
      current: event.stage,
      error: event.error ?? state.error,
      failed: true,
    };
  }

  return state;
}

/** Advance a stage after its request succeeds, without moving past an event that already did. */
export function markStageDone(state: ActionProgressState, stage: string): ActionProgressState {
  if (state.failed) return state;
  const index = state.stages.indexOf(stage);
  if (index < 0 || state.completed >= index + 1) return state;
  const completed = index + 1;
  return {
    ...state,
    completed,
    percent: progressPercent(completed, state.stages.length),
  };
}

export function actionStages(
  action:
    | "start"
    | "stop"
    | "restart"
    | "delete"
    | "export"
    | "save"
    | "upsert_secret"
    | "delete_secret"
    | "create"
    | "set_secrets"
    | "deploy",
  site: SiteProgressInput = {},
): string[] {
  switch (action) {
    case "start":
      return ["starting", "checking"];
    case "stop":
      return ["stopping", "checking"];
    case "restart":
      return ["stopping", "starting", "checking"];
    case "export":
      return ["exporting"];
    case "save":
    case "upsert_secret":
    case "set_secrets":
      return ["saving"];
    case "delete_secret":
      return ["deleting"];
    case "create":
      return ["creating"];
    case "delete":
      return deleteStages(site);
    case "deploy":
      return deployStages(site);
  }
}

export function wizardStages(site: SiteProgressInput & { writeSecrets: boolean }): string[] {
  const stages = ["creating"];
  if (site.writeSecrets) stages.push("saving");
  stages.push(...deployStages(site));
  return stages;
}

/** Matches sites.extractHost: a certificate stage exists only when the primary URL has a host. */
export function hasPrimaryHost(url?: string): boolean {
  let host = (url ?? "").trim();
  if (host.startsWith("https://")) host = host.slice("https://".length);
  else if (host.startsWith("http://")) host = host.slice("http://".length);
  const slash = host.indexOf("/");
  if (slash >= 0) host = host.slice(0, slash);
  return host.trim() !== "";
}

function deleteStages(site: SiteProgressInput): string[] {
  if (site.site_type === "telegram_bot") return ["stopping", "deleting"];
  const stages = ["stopping", "removing_proxy"];
  if (hasPrimaryHost(site.primary_url)) stages.push("removing_certificate");
  stages.push("deleting");
  return stages;
}

function deployStages(site: SiteProgressInput): string[] {
  if (site.site_type === "telegram_bot") {
    return ["cloning", "building", "starting", "cleaning"];
  }
  const stages = [
    "cloning",
    "building",
    site.docker_network_host ? "host_network" : "allocating_port",
    "starting",
    "writing_nginx",
    "testing_nginx",
    "reloading_nginx",
  ];
  if (site.nginx_ssl_enabled) {
    stages.push(
      "issuing_ssl",
      "updating_nginx_https",
      "testing_nginx_https",
      "reloading_nginx_https",
    );
  }
  stages.push("cleaning");
  return stages;
}

export function parseStepLog(message: string): { id: string; text: string } | null {
  const match = STEP_LOG.exec(message);
  if (!match) return null;
  return { id: match[1], text: match[2] };
}

export function stripStepPrefix(message: string): string {
  return parseStepLog(message)?.text ?? message;
}

export function deployProgressFromLogs(
  stages: readonly string[],
  status: string,
  messages: readonly string[],
): DeployProgress {
  let lastIndex = -1;
  for (const message of messages) {
    const step = parseStepLog(message);
    if (!step) continue;
    const index = stages.indexOf(step.id);
    if (index < 0) continue;
    lastIndex = index;
  }

  if (status.toLowerCase() === "succeeded") {
    return {
      completed: stages.length,
      current: stages[stages.length - 1] ?? "",
      percent: progressPercent(stages.length, stages.length),
    };
  }

  if (status.toLowerCase() === "failed") {
    const completed = lastIndex < 0 ? 0 : lastIndex;
    return {
      completed,
      current: stages[lastIndex >= 0 ? lastIndex : 0] ?? "",
      percent: progressPercent(completed, stages.length),
    };
  }

  if (lastIndex < 0) {
    return {
      completed: 0,
      current: stages[0] ?? "",
      percent: 0,
    };
  }

  return {
    completed: lastIndex,
    current: stages[lastIndex] ?? "",
    percent: progressPercent(lastIndex, stages.length),
  };
}

export function parseSseBuffer(buffer: string): { frames: SseFrame[]; rest: string } {
  const parts = buffer.split(/\r?\n\r?\n/);
  const complete = /\r?\n\r?\n$/.test(buffer);
  const rest = complete ? "" : (parts.pop() ?? "");
  const frames: SseFrame[] = [];
  for (const part of parts) {
    const frame = parseSseBlock(part);
    if (frame) frames.push(frame);
  }
  return { frames, rest };
}

export function parseSseBlock(block: string): SseFrame | null {
  let event = "message";
  const data: string[] = [];
  let sawField = false;
  for (const line of block.split(/\r?\n/)) {
    if (!line || line.startsWith(":")) continue;
    if (line.startsWith("event:")) {
      sawField = true;
      event = line.slice("event:".length).trim();
    } else if (line.startsWith("data:")) {
      sawField = true;
      let value = line.slice("data:".length);
      if (value.startsWith(" ")) value = value.slice(1);
      data.push(value);
    }
  }
  if (!sawField) return null;
  return { event, data: data.join("\n") };
}
