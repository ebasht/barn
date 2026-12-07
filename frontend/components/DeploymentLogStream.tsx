"use client";

import { useEffect, useRef, useState } from "react";
import { api } from "@/lib/api";
import { stripStepPrefix } from "@/lib/action-progress";
import { useI18n } from "@/lib/i18n/context";
import { useLogViewerScroll } from "@/lib/use-log-viewer-scroll";
import type { DeploymentLog } from "@/lib/types";

export function useDeploymentLogFeed(deploymentId: string | null, initialStatus?: string) {
  const [logs, setLogs] = useState<DeploymentLog[]>([]);
  const [status, setStatus] = useState(initialStatus ?? "pending");
  const [followedId, setFollowedId] = useState<string | null>(null);
  const initialStatusRef = useRef(initialStatus);
  initialStatusRef.current = initialStatus;

  useEffect(() => {
    const seeded = initialStatusRef.current ?? "pending";
    if (!deploymentId) {
      setLogs([]);
      setStatus(seeded);
      setFollowedId(null);
      return;
    }

    setLogs([]);
    setStatus(seeded);
    setFollowedId(deploymentId);
    const es = api.streamDeploymentLogs(deploymentId);

    es.addEventListener("log", (ev) => {
      try {
        const data = JSON.parse((ev as MessageEvent).data) as DeploymentLog;
        setLogs((prev) => {
          if (prev.some((l) => l.id === data.id)) return prev;
          return [...prev, data];
        });
      } catch {
        /* ignore parse errors */
      }
    });

    es.addEventListener("done", (ev) => {
      try {
        const data = JSON.parse((ev as MessageEvent).data) as { status: string };
        if (data.status) setStatus(data.status);
      } catch {
        /* ignore */
      }
      es.close();
    });

    es.onerror = () => es.close();

    return () => es.close();
  }, [deploymentId]);

  return {
    deploymentId: followedId,
    logs,
    messages: logs.map((log) => log.message),
    status,
  };
}

export function DeploymentLogStream({
  deploymentId,
  initialStatus,
  onUpdate,
}: {
  deploymentId: string;
  initialStatus?: string;
  onUpdate?: (update: { deploymentId: string; messages: string[]; status: string }) => void;
}) {
  const { t, formatTime } = useI18n();
  const { logs, status } = useDeploymentLogFeed(deploymentId, initialStatus);
  const viewerRef = useRef<HTMLDivElement>(null);
  const onUpdateRef = useRef(onUpdate);
  onUpdateRef.current = onUpdate;

  useEffect(() => {
    onUpdateRef.current?.({
      deploymentId,
      messages: logs.map((log) => log.message),
      status,
    });
  }, [deploymentId, logs, status]);

  useLogViewerScroll(viewerRef, logs.length);

  const statusKey = status.toLowerCase();
  const statusLabel =
    statusKey === "active" ||
    statusKey === "pending" ||
    statusKey === "running" ||
    statusKey === "succeeded" ||
    statusKey === "failed" ||
    statusKey === "cancelled"
      ? t(`status.${statusKey}`)
      : status;

  return (
    <div>
      <p style={{ marginBottom: "0.75rem" }}>
        {t("logs.status")}: <strong>{statusLabel}</strong>
      </p>
      <div className="log-viewer" ref={viewerRef}>
        {logs.length === 0 && (
          <span style={{ color: "var(--muted)" }}>{t("logs.waitingDeployment")}</span>
        )}
        {logs.map((log) => (
          <div key={log.id} className={`log-line-${log.level}`}>
            [{formatTime(log.created_at)}] {stripStepPrefix(log.message)}
          </div>
        ))}
      </div>
    </div>
  );
}
