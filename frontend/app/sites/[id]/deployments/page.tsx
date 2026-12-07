"use client";

import Link from "next/link";
import { useParams } from "next/navigation";
import { Fragment, useCallback, useEffect, useRef, useState } from "react";
import { ActionProgress } from "@/components/ActionProgress";
import { DeploymentLogStream } from "@/components/DeploymentLogStream";
import { SiteTabs } from "@/components/SiteTabs";
import { StatusBadge } from "@/components/StatusBadge";
import { actionStages, deployProgressFromLogs } from "@/lib/action-progress";
import { api, ApiError } from "@/lib/api";
import { useI18n } from "@/lib/i18n/context";
import { useIsMobile } from "@/lib/use-is-mobile";
import type { Deployment, Site } from "@/lib/types";

export default function SiteDeploymentsPage() {
  const { id } = useParams<{ id: string }>();
  const { t, formatDateTime } = useI18n();
  const isMobile = useIsMobile();
  const [site, setSite] = useState<Site | null>(null);
  const [deployments, setDeployments] = useState<Deployment[]>([]);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [deploying, setDeploying] = useState(false);
  const [deployPostFailed, setDeployPostFailed] = useState(false);
  const [failedDeployId, setFailedDeployId] = useState<string | null>(null);
  const [logSnap, setLogSnap] = useState<{
    deploymentId: string;
    messages: string[];
    status: string;
  } | null>(null);
  const sawActiveRef = useRef<string | null>(null);
  const terminalRef = useRef<string | null>(null);
  const onLogUpdate = useCallback(
    (update: { deploymentId: string; messages: string[]; status: string }) => {
      setLogSnap(update);
    },
    [],
  );

  const load = useCallback(async () => {
    try {
      const [s, deps] = await Promise.all([
        api.getSite(id),
        api.listDeployments(id),
      ]);
      setSite(s);
      setDeployments(deps);
      if (!selectedId && deps[0]) setSelectedId(deps[0].id);
      setError(null);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : t("siteDeployments.loadFailed"));
    }
  }, [id, selectedId, t]);

  useEffect(() => {
    load();
    const timer = setInterval(load, 3000);
    return () => clearInterval(timer);
  }, [load]);

  const handleDeploy = async () => {
    setDeploying(true);
    setDeployPostFailed(false);
    setError(null);
    try {
      const dep = await api.deploySite(id);
      sawActiveRef.current = dep.id;
      setFailedDeployId(null);
      setSelectedId(dep.id);
      await load();
    } catch (e) {
      const message = e instanceof ApiError ? e.message : t("site.deployFailed");
      setDeployPostFailed(true);
      await load();
      setError(message);
    } finally {
      setDeploying(false);
    }
  };

  const selected = deployments.find((d) => d.id === selectedId);
  if (selected && (selected.status === "pending" || selected.status === "running")) {
    sawActiveRef.current = selected.id;
  }

  useEffect(() => {
    if (selected?.status === "failed" && sawActiveRef.current === selected.id) {
      setFailedDeployId(selected.id);
    }
  }, [selected]);

  useEffect(() => {
    if (!logSnap) return;
    if (logSnap.status !== "failed" && logSnap.status !== "succeeded") return;
    const watched = sawActiveRef.current === logSnap.deploymentId;
    if (logSnap.status === "failed" && watched) {
      setFailedDeployId(logSnap.deploymentId);
    }
    if (!watched) return;
    const key = `${logSnap.deploymentId}:${logSnap.status}`;
    if (terminalRef.current === key) return;
    terminalRef.current = key;
    void load();
  }, [logSnap, load]);

  const snap = logSnap?.deploymentId === selected?.id ? logSnap : null;
  const logStatus = deploying ? "running" : (snap?.status ?? selected?.status ?? "pending");
  const deployPlan = site ? actionStages("deploy", site) : [];
  const selectedLive = selected?.status === "pending" || selected?.status === "running";
  const heldFailure =
    selected?.status === "failed" &&
    (failedDeployId === selected.id || sawActiveRef.current === selected.id);
  const showDeployBar =
    deployPlan.length > 0 &&
    (deployPostFailed ||
      deploying ||
      ((selectedLive || heldFailure) && logStatus !== "succeeded"));
  const deploySnapshot = deployProgressFromLogs(
    deployPlan,
    deployPostFailed ? "failed" : logStatus,
    deploying || deployPostFailed ? [] : (snap?.messages ?? []),
  );

  const logsPanel = selected ? (
    <>
      <h3 style={{ marginTop: 0 }}>{t("siteDeployments.deploymentLogs")}</h3>
      <p style={{ fontSize: "0.875rem", color: "var(--muted)", marginBottom: "0.75rem" }}>
        {t("common.id")}: <code className="deployments-log-id">{selected.id}</code>
      </p>
      <DeploymentLogStream
        key={selected.id}
        deploymentId={selected.id}
        initialStatus={selected.status}
        onUpdate={onLogUpdate}
      />
    </>
  ) : (
    <p style={{ color: "var(--muted)" }}>{t("siteDeployments.selectDeployment")}</p>
  );

  return (
    <div>
      <div
        style={{
          display: "flex",
          justifyContent: "space-between",
          alignItems: "center",
        }}
      >
        <h1>{site?.name ?? t("siteDeployments.title")}</h1>
        <button
          type="button"
          className="btn"
          onClick={handleDeploy}
          disabled={deploying}
        >
          {deploying ? t("site.starting") : t("siteDeployments.newDeployment")}
        </button>
      </div>
      {showDeployBar && deploySnapshot.current ? (
        <ActionProgress
          percent={deploySnapshot.percent}
          label={t(`progress.stages.${deploySnapshot.current}`)}
        />
      ) : null}

      <SiteTabs siteId={id} active="deployments" />
      {error && <div className="alert alert-error">{error}</div>}

      <div className="deployments-layout">
        <div className="card deployments-list" style={{ padding: 0 }}>
          <table className="table">
            <thead>
              <tr>
                <th>{t("common.status")}</th>
                <th>{t("common.created")}</th>
              </tr>
            </thead>
            <tbody>
              {deployments.map((d) => (
                <Fragment key={d.id}>
                  <tr
                    onClick={() => setSelectedId(d.id)}
                    style={{
                      cursor: "pointer",
                      background:
                        d.id === selectedId ? "var(--surface-hover)" : undefined,
                    }}
                  >
                    <td>
                      <StatusBadge status={d.status} />
                      <div style={{ fontSize: "0.75rem", color: "var(--muted)" }}>
                        {d.message}
                      </div>
                    </td>
                    <td>{formatDateTime(d.created_at)}</td>
                  </tr>
                  {isMobile && d.id === selectedId && selected && (
                    <tr className="deployments-inline-logs">
                      <td colSpan={2}>{logsPanel}</td>
                    </tr>
                  )}
                </Fragment>
              ))}
            </tbody>
          </table>
          {deployments.length === 0 && (
            <p style={{ padding: "1rem", color: "var(--muted)" }}>
              {t("siteDeployments.noDeployments")}
            </p>
          )}
        </div>

        {!isMobile && (
          <div className="card deployments-side-logs">{logsPanel}</div>
        )}
      </div>

      <Link href={`/sites/${id}`} style={{ marginTop: "1rem", display: "inline-block" }}>
        {t("siteDeployments.backToOverview")}
      </Link>
    </div>
  );
}
