import assert from "node:assert/strict";
import { describe, it } from "node:test";
import {
  actionStages,
  deployProgressFromLogs,
  initialActionProgress,
  parseSseBuffer,
  progressPercent,
  reduceActionProgress,
  stripStepPrefix,
} from "./action-progress.ts";

describe("progress percent", () => {
  it("rounds completed over total and covers empty and full", () => {
    assert.equal(progressPercent(1, 3), 33);
    assert.equal(progressPercent(2, 3), 67);
    assert.equal(progressPercent(1, 2), 50);
    assert.equal(progressPercent(0, 3), 0);
    assert.equal(progressPercent(0, 2), 0);
    assert.equal(progressPercent(3, 3), 100);
    assert.equal(progressPercent(2, 2), 100);
  });
});

describe("synchronous stage reducer", () => {
  it("keeps restart at 33 when starting fails after stopping is done", () => {
    let state = initialActionProgress(actionStages("restart"));
    state = reduceActionProgress(state, { stage: "stopping", phase: "start" });
    state = reduceActionProgress(state, { stage: "stopping", phase: "done" });
    assert.equal(state.percent, 33);
    state = reduceActionProgress(state, { stage: "starting", phase: "start" });
    state = reduceActionProgress(state, {
      stage: "starting",
      phase: "error",
      error: "container did not start",
    });

    assert.equal(state.completed, 1);
    assert.equal(state.percent, 33);
    assert.equal(state.error, "container did not start");
    assert.equal(state.failed, true);
    assert.deepEqual(state.stages.slice(0, state.completed), ["stopping"]);
    assert.ok(state.completed < state.stages.indexOf("starting") + 1);
    assert.ok(state.completed < state.stages.indexOf("checking") + 1);
  });

  it("stays at 0 when the first stage fails", () => {
    let state = initialActionProgress(actionStages("start"));
    assert.equal(state.completed, 0);
    assert.equal(state.percent, 0);
    assert.equal(state.current, "starting");
    state = reduceActionProgress(state, { stage: "starting", phase: "start" });
    state = reduceActionProgress(state, { stage: "starting", phase: "error", error: "no image" });
    assert.equal(state.completed, 0);
    assert.equal(state.percent, 0);
    assert.equal(state.error, "no image");
    assert.deepEqual(state.stages.slice(0, state.completed), []);
  });

  it("includes certificate removal only when the primary URL has a host", () => {
    assert.deepEqual(actionStages("delete", { site_type: "telegram_bot", primary_url: "https://bot.example" }), [
      "stopping",
      "deleting",
    ]);
    assert.deepEqual(actionStages("delete", { site_type: "web", primary_url: "https://app.example" }), [
      "stopping",
      "removing_proxy",
      "removing_certificate",
      "deleting",
    ]);
    assert.equal(
      actionStages("delete", { site_type: "web", primary_url: "https://" }).includes("removing_certificate"),
      false,
    );
    assert.equal(
      actionStages("delete", { site_type: "web", primary_url: "" }).includes("removing_certificate"),
      false,
    );
  });
});

describe("deploy plans and log progress", () => {
  it("omits skipped deploy steps", () => {
    const bot = actionStages("deploy", {
      site_type: "telegram_bot",
      docker_network_host: true,
      nginx_ssl_enabled: true,
    });
    assert.deepEqual(bot, ["cloning", "building", "starting", "cleaning"]);
    assert.equal(bot.includes("issuing_ssl"), false);

    const site = actionStages("deploy", {
      site_type: "web",
      docker_network_host: false,
      nginx_ssl_enabled: false,
    });
    assert.equal(site.includes("issuing_ssl"), false);
    assert.equal(site.includes("allocating_port"), true);
    assert.equal(site.includes("host_network"), false);

    const hostNetwork = actionStages("deploy", {
      site_type: "web",
      docker_network_host: true,
      nginx_ssl_enabled: false,
    });
    assert.equal(hostNetwork.includes("issuing_ssl"), false);
    assert.equal(hostNetwork.includes("host_network"), true);
    assert.equal(hostNetwork.includes("allocating_port"), false);
    assert.deepEqual(hostNetwork, [
      "cloning",
      "building",
      "host_network",
      "starting",
      "writing_nginx",
      "testing_nginx",
      "reloading_nginx",
      "cleaning",
    ]);
  });

  it("treats the latest planned step as in progress", () => {
    const stages = actionStages("deploy", { site_type: "telegram_bot" });
    const progress = deployProgressFromLogs(stages, "running", [
      "step:cloning Cloning https://example.com/app.git",
      "plain log line",
      "step:not_a_plan_step Ignored",
      "step:building Building image",
    ]);
    assert.equal(progress.current, "building");
    assert.equal(progress.completed, 1);
    assert.equal(stripStepPrefix("step:building Building image"), "Building image");
  });

  it("freezes a failed deploy on the first logged step at 0", () => {
    const stages = actionStages("deploy", { site_type: "telegram_bot" });
    const progress = deployProgressFromLogs(stages, "failed", [
      "step:cloning Cloning https://example.com/app.git",
    ]);
    assert.equal(progress.completed, 0);
    assert.equal(progress.percent, 0);
    assert.equal(progress.current, "cloning");
  });

  it("marks a succeeded deploy complete", () => {
    const stages = actionStages("deploy", { site_type: "web", nginx_ssl_enabled: false });
    const progress = deployProgressFromLogs(stages, "succeeded", [
      "step:cloning Cloning https://example.com/app.git",
    ]);
    assert.equal(progress.percent, 100);
    assert.equal(progress.completed, stages.length);
  });
});

describe("SSE block parser", () => {
  it("splits event and data frames and keeps a partial trailing chunk", () => {
    const first = parseSseBuffer(
      'event: stage\ndata: {"stage":"stopping","phase":"start"}\n\nevent: result\ndata: {"ok":',
    );
    assert.equal(first.frames.length, 1);
    assert.equal(first.frames[0]?.event, "stage");
    assert.deepEqual(JSON.parse(first.frames[0]?.data ?? ""), {
      stage: "stopping",
      phase: "start",
    });
    assert.equal(first.rest, 'event: result\ndata: {"ok":');

    const second = parseSseBuffer(`${first.rest}true}\n\n`);
    assert.equal(second.frames.length, 1);
    assert.equal(second.frames[0]?.event, "result");
    assert.deepEqual(JSON.parse(second.frames[0]?.data ?? ""), { ok: true });
    assert.equal(second.rest, "");
  });
});
