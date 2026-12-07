"use client";

import { useCallback, useEffect, useRef, type Dispatch, type SetStateAction } from "react";
import {
  initialActionProgress,
  reduceActionProgress,
  type ActionProgressState,
  type StageEvent,
} from "@/lib/action-progress";

export function ActionProgress({
  percent,
  label,
}: {
  percent: number;
  label: string;
}) {
  const value = Number.isFinite(percent) ? Math.max(0, Math.min(100, percent)) : 0;
  return (
    <div
      className="action-progress"
      role="progressbar"
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={value}
    >
      <div className="action-progress-track">
        <div className="action-progress-fill" style={{ width: `${value}%` }} />
      </div>
      <span className="action-progress-label">{label}</span>
    </div>
  );
}

export function beginActionProgress(
  setProgress: Dispatch<SetStateAction<ActionProgressState | null>>,
  stages: readonly string[],
): (event: StageEvent) => void {
  const initial = initialActionProgress(stages);
  setProgress(initial);
  return (event) => {
    setProgress((current) => reduceActionProgress(current ?? initial, event));
  };
}

export function isAbortError(error: unknown): boolean {
  return error instanceof Error && error.name === "AbortError";
}

export function useStreamSignals() {
  const controllers = useRef(new Set<AbortController>());

  useEffect(() => {
    const active = controllers.current;
    return () => {
      for (const controller of active) controller.abort();
      active.clear();
    };
  }, []);

  return useCallback(() => {
    const controller = new AbortController();
    controllers.current.add(controller);
    return {
      signal: controller.signal,
      finish: () => {
        controllers.current.delete(controller);
      },
    };
  }, []);
}
