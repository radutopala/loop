import { useEffect, useState } from "react";
import { fetchTask, type ScheduledTask } from "../api/tasks";

/**
 * A scheduled task, looked up while enabled and again whenever enabled turns
 * back on, so it shows the task's current next run. With delayMs, it looks
 * up only once enabled has held that long. Null without a task, before the
 * lookup lands, or when it fails.
 */
export function useTask(taskId: number | undefined, enabled: boolean, delayMs = 0): ScheduledTask | null {
  const [task, setTask] = useState<ScheduledTask | null>(null);
  useEffect(() => {
    setTask(null);
    if (!enabled || !taskId) return;
    let cancelled = false;
    const timer = setTimeout(() => {
      fetchTask(taskId)
        .then((t) => {
          if (!cancelled) setTask(t);
        })
        .catch(() => {});
    }, delayMs);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [taskId, enabled, delayMs]);
  return task;
}
