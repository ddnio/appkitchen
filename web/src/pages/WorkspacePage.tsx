import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { useLocation, useNavigate, useParams } from "react-router-dom";
import { AlertCircle, ArrowUp, ClipboardCheck, Loader2, RefreshCw, WifiOff } from "lucide-react";
import {
  ApiError,
  api,
  isAbortError,
  resolveExportableHtmlResult,
  subscribeProjectEvents,
  type EventStreamDisconnectedInfo,
} from "../api/client";
import {
  normalizeBaseOrigin,
  PublishModal,
  resolvePublishUrl,
} from "../components/PublishModal";
import { classifyStartRunError, QuotaBadge } from "../components/QuotaBadge";
import { useToast } from "../components/Toast";
import { useAuth } from "../contexts/AuthContext";
import { CodeTab } from "../components/workspace/CodeTab";
import { DataTab } from "../components/workspace/DataTab";
import {
  EventTimeline,
  type RestoreTimelineItem,
} from "../components/workspace/EventTimeline";
import { FollowAgentCanvas } from "../components/workspace/FollowAgentCanvas";
import {
  applySubmissionToSpec,
  createInitialPlanDraft,
  SKIP_AUTO_PLAN_STORAGE_KEY,
  type PlanApprovalSubmission,
  type PlanDraftState,
} from "../components/workspace/PlanApprovalCard";
import { PreviewTab } from "../components/workspace/PreviewTab";
import { ReportTab } from "../components/workspace/ReportTab";
import { StageProgressBar } from "../components/workspace/StageProgressBar";
import { VersionsTab } from "../components/workspace/VersionsTab";
import {
  WorkspaceHeader,
  type WorkspaceTabKey,
} from "../components/workspace/WorkspaceHeader";
import type {
  ActiveRunInfo,
  EngineEvent,
  PendingPlan,
  ProbeError,
  ProjectDetailResponse,
  Spec,
  StartRunPayload,
  Suggestion,
  Version,
  VersionCodeResponse,
  VersionMeta,
} from "../types";
import {
  buildTimeline,
  collectCommittedRunIds,
  collectFreshEventEffects,
  collectTerminalRunIds,
  deriveFollowState,
  mergeEvents,
  reconcileActiveRun,
  reconcileProjectSnapshotActiveRun,
} from "../utils/timeline";
import { applyConceptEvents, buildRunFlags } from "../utils/planConcepts";
import { clearPlanDrafts, loadPlanDraft, savePlanDraft } from "../utils/planDraftStorage";
import {
  getComposerDraftPageGeneration,
  loadComposerDraft,
  restoreComposerDraft,
  saveComposerDraft,
  subscribeToComposerDrafts,
} from "../utils/composerDraftStorage";

function shouldAutoPlan(): boolean {
  try {
    return localStorage.getItem(SKIP_AUTO_PLAN_STORAGE_KEY) !== "1";
  } catch {
    return true;
  }
}

interface LocationState {
  initialPrompt?: string;
  planGate?: boolean;
}

export function WorkspacePage() {
  const { id } = useParams<{ id: string }>();
  const projectId = id ?? "";
  const location = useLocation();
  const navigate = useNavigate();
  const { notify } = useToast();
  const {
    user: authUser,
    loading: authLoading,
    quota,
    siteInfo,
    updateQuota,
    refreshQuota,
    openAuthModal,
  } = useAuth();
  const authUserId = authUser?.id ?? null;
  // Read at every SSE (re)connect: signed-in streams rely on the session cookie, not ?owner=.
  const isAuthenticatedRef = useRef(false);
  isAuthenticatedRef.current = authUserId !== null;

  // Core project state
  const [detail, setDetail] = useState<ProjectDetailResponse | null>(null);
  const [loadingProject, setLoadingProject] = useState(true);
  const [projectError, setProjectError] = useState<string | null>(null);

  // Events & SSE state
  const [events, setEvents] = useState<EngineEvent[]>([]);
  const [eventsLoaded, setEventsLoaded] = useState(false);
  const [localActiveRun, setLocalActiveRun] = useState<ActiveRunInfo | null>(null);
  const [stoppingRunId, setStoppingRunId] = useState<string | null>(null);
  const [restoreItems, setRestoreItems] = useState<RestoreTimelineItem[]>([]);
  const [sseDisconnected, setSseDisconnected] = useState<EventStreamDisconnectedInfo | null>(null);
  const [sseReconnectNonce, setSseReconnectNonce] = useState(0);

  // Right panel tabs, Follow Agent mode, preview controls & version details
  const [activeTab, setActiveTab] = useState<WorkspaceTabKey>("preview");
  const [followAgent, setFollowAgent] = useState(true);
  const [inspectedSpec, setInspectedSpec] = useState<{ spec: Spec; diff: string[] } | null>(null);
  const [previewViewport, setPreviewViewport] = useState<"desktop" | "mobile">("desktop");
  const [previewRefreshNonce, setPreviewRefreshNonce] = useState(0);
  const [selectedVersionN, setSelectedVersionN] = useState<number | null>(null);
  const [versionCache, setVersionCache] = useState<Record<number, Version>>({});
  const [loadingVersionN, setLoadingVersionN] = useState<number | null>(null);
  const [codeCache, setCodeCache] = useState<Record<number, VersionCodeResponse>>({});
  const [loadingCodeN, setLoadingCodeN] = useState<number | null>(null);
  const [dataRefreshNonce, setDataRefreshNonce] = useState(0);
  const [codeDiffNonce, setCodeDiffNonce] = useState(0);
  const [publishOpen, setPublishOpen] = useState(false);
  const [publicBaseUrl, setPublicBaseUrl] = useState<string>("");

  useEffect(() => {
    let active = true;
    api
      .health()
      .then((res) => {
        if (active && res?.public_base_url) {
          setPublicBaseUrl(res.public_base_url);
        }
      })
      .catch(() => {
        // Ignore health probe errors in workspace
      });
    return () => {
      active = false;
    };
  }, []);

  // Composer & Plan Gate state
  const readDraft = useCallback(() => loadComposerDraft(projectId), [projectId]);
  const draft = useSyncExternalStore(subscribeToComposerDrafts, readDraft);
  const [planGate, setPlanGate] = useState(false);
  const [planDraft, setPlanDraft] = useState<PlanDraftState | null>(null);
  const [approvedPlanSpecs, setApprovedPlanSpecs] = useState<Record<string, Spec>>({});
  const [sending, setSending] = useState(false);
  const isComposingRef = useRef(false);

  // Resizable left pane width (desktop)
  const [leftWidth, setLeftWidth] = useState(400);
  const draggingRef = useRef(false);

  // Guards & refs
  const initialPromptSentRef = useRef(false);
  const latestSeqRef = useRef(0);
  const appliedSeqRef = useRef(0);
  const terminalRunIdsRef = useRef<Set<string>>(new Set());
  const committedRunIdsRef = useRef<Set<string>>(new Set());
  const activityRevRef = useRef(0);
  const lastSseActivityRef = useRef(0);
  const lastWatchdogPollRef = useRef(0);
  const stopAttemptRef = useRef(0);
  const followAgentRef = useRef(followAgent);
  const projectGenRef = useRef(0);
  const loadProjectGenRef = useRef(0);
  const activeProjectIdRef = useRef(projectId);
  const projectLoadAbortRef = useRef<AbortController | null>(null);
  const versionAbortRef = useRef<AbortController | null>(null);
  const codeAbortRef = useRef<Map<number, AbortController>>(new Map());

  useEffect(() => {
    followAgentRef.current = followAgent;
  }, [followAgent]);

  const loadProject = useCallback(
    async (options?: { selectLatest?: boolean; silent?: boolean }) => {
      if (!projectId) return;
      const reqProjectId = projectId;
      const projectGen = projectGenRef.current;
      const loadGen = ++loadProjectGenRef.current;
      const reqActivityRev = activityRevRef.current;

      projectLoadAbortRef.current?.abort();
      const controller = new AbortController();
      projectLoadAbortRef.current = controller;

      if (!options?.silent) setLoadingProject(true);
      setProjectError(null);
      try {
        const res = await api.getProject(reqProjectId, { signal: controller.signal });
        if (
          controller.signal.aborted ||
          projectGenRef.current !== projectGen ||
          loadProjectGenRef.current !== loadGen ||
          activeProjectIdRef.current !== reqProjectId
        ) {
          return;
        }
        setDetail(res);
        // Reconcile snapshot active_run against authoritative terminal run IDs so neither a stale
        // active snapshot reinstates a finished run nor a stale idle snapshot clobbers a newer run.
        const activityRevMatched = activityRevRef.current === reqActivityRev;
        setLocalActiveRun((prev) =>
          reconcileProjectSnapshotActiveRun({
            currentActiveRun: prev,
            snapshotActiveRun: res.active_run,
            terminalRunIds: terminalRunIdsRef.current,
            activityRevMatched,
          })
        );
        const sorted = [...(res.versions ?? [])].sort((a, b) => b.n - a.n);
        const latestN = sorted[0]?.n ?? res.state?.current?.n ?? null;
        setSelectedVersionN((prev) => {
          if (options?.selectLatest || prev === null) return latestN;
          if (sorted.some((v) => v.n === prev)) return prev;
          return latestN;
        });
      } catch (err) {
        if (
          controller.signal.aborted ||
          isAbortError(err) ||
          projectGenRef.current !== projectGen ||
          activeProjectIdRef.current !== reqProjectId
        ) {
          return;
        }
        setProjectError(err instanceof Error ? err.message : "加载项目失败");
      } finally {
        if (projectLoadAbortRef.current === controller) {
          projectLoadAbortRef.current = null;
        }
        if (
          !options?.silent &&
          !controller.signal.aborted &&
          projectGenRef.current === projectGen &&
          loadProjectGenRef.current === loadGen
        ) {
          setLoadingProject(false);
        }
      }
    },
    [projectId]
  );

  // Reset state and cancel in-flight requests when switching project ID or unmounting
  useEffect(() => {
    projectGenRef.current += 1;
    const projectGen = projectGenRef.current;
    activeProjectIdRef.current = projectId;
    projectLoadAbortRef.current?.abort();
    projectLoadAbortRef.current = null;
    versionAbortRef.current?.abort();
    versionAbortRef.current = null;
    for (const ctrl of codeAbortRef.current.values()) {
      ctrl.abort();
    }
    codeAbortRef.current.clear();

    initialPromptSentRef.current = false;
    latestSeqRef.current = 0;
    appliedSeqRef.current = 0;
    terminalRunIdsRef.current = new Set();
    committedRunIdsRef.current = new Set();
    activityRevRef.current += 1;
    lastSseActivityRef.current = Date.now();
    lastWatchdogPollRef.current = 0;
    setDetail(null);
    setProjectError(null);
    setEvents([]);
    setEventsLoaded(false);
    setRestoreItems([]);
    setVersionCache({});
    setCodeCache({});
    setLoadingVersionN(null);
    setLoadingCodeN(null);
    setSelectedVersionN(null);
    setLocalActiveRun(null);
    setStoppingRunId(null);
    setSending(false);
    isComposingRef.current = false;
    setSseDisconnected(null);
    setActiveTab("preview");
    setFollowAgent(true);
    setInspectedSpec(null);
    setPlanDraft(null);
    setApprovedPlanSpecs({});
    setPlanGate(false);

    if (!projectId) return;

    void loadProject({ selectLatest: true });

    const eventsController = new AbortController();
    api
      .listEvents(projectId, 0, { signal: eventsController.signal })
      .then((res) => {
        if (eventsController.signal.aborted || projectGenRef.current !== projectGen) return;
        const list = res.events ?? [];
        let maxSeq = 0;
        for (const item of list) {
          if (item.seq > maxSeq) maxSeq = item.seq;
        }
        collectTerminalRunIds(list, terminalRunIdsRef.current);
        collectCommittedRunIds(list, committedRunIdsRef.current);
        latestSeqRef.current = maxSeq;
        appliedSeqRef.current = maxSeq;
        activityRevRef.current += 1;
        lastSseActivityRef.current = Date.now();
        setLocalActiveRun((prev) => reconcileActiveRun(prev, terminalRunIdsRef.current));
        setEvents(list);
        setEventsLoaded(true);
      })
      .catch((err) => {
        if (eventsController.signal.aborted || isAbortError(err) || projectGenRef.current !== projectGen) {
          return;
        }
        setEventsLoaded(true);
      });

    return () => {
      projectGenRef.current += 1;
      eventsController.abort();
      projectLoadAbortRef.current?.abort();
      projectLoadAbortRef.current = null;
      versionAbortRef.current?.abort();
      versionAbortRef.current = null;
      for (const ctrl of codeAbortRef.current.values()) {
        ctrl.abort();
      }
      codeAbortRef.current.clear();
    };
  }, [projectId, loadProject]);

  const applyIncomingEvents = useCallback(
    (incoming: EngineEvent[]) => {
      if (incoming.length === 0) return;

      const terminalRunIds = collectTerminalRunIds(incoming, terminalRunIdsRef.current);
      setStoppingRunId((prev) => (prev && terminalRunIds.has(prev) ? null : prev));
      const effects = collectFreshEventEffects(
        incoming,
        appliedSeqRef.current,
        committedRunIdsRef.current
      );
      if (effects.maxSeq > latestSeqRef.current) {
        latestSeqRef.current = effects.maxSeq;
      }

      setEvents((prev) => mergeEvents(prev, incoming));

      // Guard all side effects strictly on ev.seq > appliedSeqRef.current so delayed
      // watchdog polls or overlapping SSE replays never revert selectedVersionN or clobber active-run state.
      if (effects.freshCount === 0) {
        setLocalActiveRun((prev) => reconcileActiveRun(prev, terminalRunIdsRef.current));
        return;
      }

      appliedSeqRef.current = effects.nextAppliedSeq;
      activityRevRef.current += 1;

      for (const runId of effects.committedRunIds) {
        committedRunIdsRef.current.add(runId);
      }
      for (const runId of effects.terminalRunIds) {
        terminalRunIdsRef.current.add(runId);
      }

      if (
        effects.latestStarted &&
        !terminalRunIdsRef.current.has(effects.latestStarted.run_id)
      ) {
        setLocalActiveRun(effects.latestStarted);
        setInspectedSpec(null);
      }

      const effectiveCommittedVer = effects.committedVer ?? effects.recoveredVersion;
      if (effectiveCommittedVer !== null) {
        setSelectedVersionN(effectiveCommittedVer);
        if (followAgentRef.current) {
          setInspectedSpec(null);
          setActiveTab("preview");
        }
      }

      if (effects.sawRunFinishedOrError) {
        setLocalActiveRun((prev) => reconcileActiveRun(prev, terminalRunIdsRef.current));
        void refreshQuota();
      } else if (effects.sawConceptImageReady) {
        void refreshQuota();
      }

      if (effectiveCommittedVer !== null || effects.sawRunFinishedOrError) {
        setDataRefreshNonce((n) => n + 1);
        void loadProject({
          selectLatest: effectiveCommittedVer !== null,
          silent: true,
        });
      }
    },
    [loadProject, refreshQuota]
  );

  // Subscribe to SSE after initial event list replay finishes (with finite backoff & terminal error guard)
  useEffect(() => {
    if (!projectId || !eventsLoaded) return;
    lastSseActivityRef.current = Date.now();

    const unsubscribe = subscribeProjectEvents(projectId, latestSeqRef.current, {
      getAfterSeq: () => latestSeqRef.current,
      isAuthenticated: () => isAuthenticatedRef.current,
      onOpen: () => {
        lastSseActivityRef.current = Date.now();
        setSseDisconnected(null);
      },
      onHeartbeat: () => {
        lastSseActivityRef.current = Date.now();
        setSseDisconnected(null);
      },
      onError: () => {
        // Bounded reconnect & auth/existence probe handled by subscribeProjectEvents.
      },
      onFatalError: (info) => {
        setSseDisconnected(info);
      },
      onDisconnected: (info) => {
        setSseDisconnected(info);
      },
      onEvent: (ev) => {
        lastSseActivityRef.current = Date.now();
        setSseDisconnected(null);
        applyIncomingEvents([ev]);
      },
    });

    return () => {
      unsubscribe();
    };
  }, [projectId, eventsLoaded, sseReconnectNonce, applyIncomingEvents]);

  // During stop, check both endpoints every 3s even if SSE has disconnected.
  // Otherwise, poll only when the active run's stream goes quiet.
  useEffect(() => {
    if (!projectId || (!stoppingRunId && (!eventsLoaded || !localActiveRun || sseDisconnected))) return;

    const projectGen = projectGenRef.current;
    let cancelled = false;
    let polling = false;
    let pollController: AbortController | null = null;
    const SILENCE_THRESHOLD_MS = 20_000;
    const POLL_COOLDOWN_MS = 8_000;

    const tick = async () => {
      if (cancelled || polling || projectGenRef.current !== projectGen) return;
      const now = Date.now();
      if (!stoppingRunId) {
        if (now - lastSseActivityRef.current < SILENCE_THRESHOLD_MS) return;
        if (now - lastWatchdogPollRef.current < POLL_COOLDOWN_MS) return;
      }

      polling = true;
      lastWatchdogPollRef.current = now;
      const pollActivityRev = activityRevRef.current;
      const pollStartSeq = latestSeqRef.current;
      pollController?.abort();
      const controller = new AbortController();
      pollController = controller;

      try {
        const [evRes, detailRes] = await Promise.all([
          api
            .listEvents(projectId, pollStartSeq, { signal: controller.signal })
            .catch(() => null),
          api.getProject(projectId, { signal: controller.signal }).catch(() => null),
        ]);
        if (cancelled || controller.signal.aborted || projectGenRef.current !== projectGen) return;

        // Check whether SSE or user actions advanced state while this poll was in flight.
        const staleSnapshot =
          activityRevRef.current !== pollActivityRev || latestSeqRef.current > pollStartSeq;

        let pollStartedRun = false;
        if (evRes?.events && evRes.events.length > 0) {
          const freshPreview = collectFreshEventEffects(
            evRes.events,
            appliedSeqRef.current,
            committedRunIdsRef.current
          );
          if (freshPreview.freshCount > 0) {
            lastSseActivityRef.current = Date.now();
            pollStartedRun = Boolean(
              freshPreview.latestStarted && !freshPreview.sawRunFinishedOrError
            );
          }
          applyIncomingEvents(evRes.events);
        }

        const stoppedRunIsAbsent =
          stoppingRunId && detailRes && !staleSnapshot &&
          detailRes.active_run?.run_id !== stoppingRunId;
        if (stoppedRunIsAbsent) {
          // The backend has released this run even if its terminal event has not reached us yet.
          terminalRunIdsRef.current.add(stoppingRunId);
          setStoppingRunId((prev) => (prev === stoppingRunId ? null : prev));
        }

        if (detailRes && !staleSnapshot) {
          setDetail(detailRes);
          // Reconcile snapshot active_run against authoritative terminal run IDs so an
          // earlier detail snapshot in this poll never reinstates a run just finished by evRes.
          const candidateActiveRun = reconcileActiveRun(
            detailRes.active_run,
            terminalRunIdsRef.current
          );
          if (candidateActiveRun !== null) {
            setLocalActiveRun(candidateActiveRun);
          } else if ((evRes !== null || stoppedRunIsAbsent) && !pollStartedRun) {
            setLocalActiveRun(null);
          }
          const sorted = [...(detailRes.versions ?? [])].sort((a, b) => b.n - a.n);
          const latestN = sorted[0]?.n ?? detailRes.state?.current?.n ?? null;
          if (latestN) {
            setSelectedVersionN((prev) => (prev === null ? latestN : prev));
          }
        }
      } finally {
        if (pollController === controller) {
          pollController = null;
        }
        polling = false;
      }
    };

    const timer = window.setInterval(() => {
      void tick();
    }, stoppingRunId ? 3_000 : 4_000);

    return () => {
      cancelled = true;
      pollController?.abort();
      window.clearInterval(timer);
    };
  }, [projectId, eventsLoaded, localActiveRun, sseDisconnected, stoppingRunId, applyIncomingEvents]);

  useEffect(() => {
    if (!projectId || !stoppingRunId) return;
    const timeout = window.setTimeout(() => {
      stopAttemptRef.current += 1;
      setStoppingRunId((prev) => (prev === stoppingRunId ? null : prev));
      void loadProject({ silent: true });
    }, 60_000);
    return () => window.clearTimeout(timeout);
  }, [projectId, stoppingRunId, loadProject]);

  const startRun = useCallback(
    async (payload: StartRunPayload): Promise<boolean> => {
      if (!projectId) return false;
      const projectGen = projectGenRef.current;
      setSending(true);
      try {
        const res = await api.startRun(projectId, payload);
        if (projectGenRef.current !== projectGen) return true;
        activityRevRef.current += 1;
        lastSseActivityRef.current = Date.now();
        lastWatchdogPollRef.current = 0;
        const startedRun = reconcileActiveRun(
          {
            run_id: res.run_id,
            status: "running",
            started_at: new Date().toISOString(),
          },
          terminalRunIdsRef.current
        );
        if (startedRun) {
          setLocalActiveRun(startedRun);
        }
        if (payload.source === "plan_approve" || payload.source === "chat") {
          setDetail((prev) =>
            prev && prev.state?.pending_plan
              ? {
                  ...prev,
                  state: {
                    ...prev.state,
                    pending_plan: null,
                  },
                }
              : prev
          );
        }
        setFollowAgent(true);
        setInspectedSpec(null);
        return true;
      } catch (err) {
        if (projectGenRef.current !== projectGen) return false;
        const outcome = classifyStartRunError(err, {
          user: authUser,
          quota,
          siteInfo,
        });
        if (outcome.shouldUpdateQuota) {
          if (outcome.quota) {
            updateQuota(outcome.quota);
          } else {
            void refreshQuota();
          }
        }
        notify(outcome.message, outcome.toastKind);
        if (outcome.openAuth) {
          openAuthModal({
            mode: siteInfo?.registration_mode === "closed" ? "login" : "register",
            contextLabel: outcome.authContextLabel,
            defaultClaimGuest: true,
          });
        }
        if (outcome.kind === "conflict") {
          void loadProject({ silent: true });
        }
        return false;
      } finally {
        if (projectGenRef.current === projectGen) setSending(false);
      }
    },
    [projectId, notify, loadProject, updateQuota, refreshQuota, authUser, siteInfo, quota, openAuthModal]
  );

  // Trigger initial prompt passed from HomePage
  useEffect(() => {
    const state = location.state as LocationState | null;
    const initialDraft = state?.initialPrompt ?? "";
    const initialPrompt = initialDraft.trim();
    if (!initialPrompt || !projectId || !eventsLoaded || initialPromptSentRef.current) {
      return;
    }
    const initialPlanGate = Boolean(state?.planGate);
    initialPromptSentRef.current = true;
    setPlanGate(initialPlanGate);
    const draftPageGeneration = getComposerDraftPageGeneration();
    navigate(location.pathname, { replace: true, state: null });
    void startRun({
      message: initialPrompt,
      source: "chat",
      ...buildRunFlags({
        planGate: initialPlanGate,
        hasVersions: false,
        autoPlan: shouldAutoPlan(),
      }),
    }).then((ok) => {
      if (!ok) restoreComposerDraft(projectId, initialDraft, draftPageGeneration);
    });
  }, [location.state, location.pathname, projectId, eventsLoaded, navigate, startRun]);

  // Fetch full Version detail (report/spec) lazily when ReportTab is opened
  const fetchVersionDetail = useCallback(
    async (n: number) => {
      if (!projectId || n <= 0) return;
      if (versionCache[n]) return;
      const reqProjectId = projectId;
      const projectGen = projectGenRef.current;

      versionAbortRef.current?.abort();
      const controller = new AbortController();
      versionAbortRef.current = controller;

      setLoadingVersionN(n);
      try {
        const { version } = await api.getVersion(reqProjectId, n, {
          signal: controller.signal,
        });
        if (
          controller.signal.aborted ||
          projectGenRef.current !== projectGen ||
          activeProjectIdRef.current !== reqProjectId
        ) {
          return;
        }
        setVersionCache((prev) => ({ ...prev, [version.n]: version }));
      } catch (err) {
        if (controller.signal.aborted || isAbortError(err)) return;
        // Handled cleanly in tabs
      } finally {
        if (versionAbortRef.current === controller) {
          versionAbortRef.current = null;
        }
        if (!controller.signal.aborted && projectGenRef.current === projectGen) {
          setLoadingVersionN((curr) => (curr === n ? null : curr));
        }
      }
    },
    [projectId, versionCache]
  );

  // Fetch version source code/files lazily via /versions/:n/code when CodeTab is opened
  const fetchVersionCode = useCallback(
    async (n: number) => {
      if (!projectId || n <= 0) return;
      if (codeCache[n]) return;
      const reqProjectId = projectId;
      const projectGen = projectGenRef.current;

      codeAbortRef.current.get(n)?.abort();
      const controller = new AbortController();
      codeAbortRef.current.set(n, controller);

      setLoadingCodeN(n);
      try {
        const codeRes = await api.getVersionCode(reqProjectId, n, {
          signal: controller.signal,
        });
        if (
          controller.signal.aborted ||
          projectGenRef.current !== projectGen ||
          activeProjectIdRef.current !== reqProjectId
        ) {
          return;
        }
        setCodeCache((prev) => ({ ...prev, [n]: codeRes }));
      } catch (err) {
        if (controller.signal.aborted || isAbortError(err)) return;
        // Handled cleanly in CodeTab
      } finally {
        if (codeAbortRef.current.get(n) === controller) {
          codeAbortRef.current.delete(n);
        }
        if (!controller.signal.aborted && projectGenRef.current === projectGen) {
          setLoadingCodeN((curr) => (curr === n ? null : curr));
        }
      }
    },
    [projectId, codeCache]
  );

  const versions = useMemo(() => detail?.versions ?? [], [detail?.versions]);
  const selectedVersionMeta =
    selectedVersionN !== null
      ? versions.find((v) => v.n === selectedVersionN) ?? null
      : null;

  const selectedVersion = selectedVersionN ? versionCache[selectedVersionN] ?? null : null;
  const activeMetaForPrev = selectedVersionMeta ?? selectedVersion;
  const prevVersionN =
    activeMetaForPrev && (activeMetaForPrev.parent_n > 0 || activeMetaForPrev.n > 1)
      ? activeMetaForPrev.parent_n || activeMetaForPrev.n - 1
      : null;

  useEffect(() => {
    if (activeTab === "report" && selectedVersionN) {
      void fetchVersionDetail(selectedVersionN);
    }
  }, [activeTab, selectedVersionN, fetchVersionDetail]);

  useEffect(() => {
    if (activeTab === "code" && selectedVersionN) {
      void fetchVersionCode(selectedVersionN);
    }
  }, [activeTab, selectedVersionN, fetchVersionCode]);

  useEffect(() => {
    if (activeTab === "code" && prevVersionN && !codeCache[prevVersionN]) {
      void fetchVersionCode(prevVersionN);
    }
  }, [activeTab, prevVersionN, codeCache, fetchVersionCode]);

  const buildCodeVersion = useCallback(
    (n: number | null): Version | null => {
      if (!n) return null;
      const codeData = codeCache[n];
      const cachedVer = versionCache[n];
      if (!codeData && !cachedVer) return null;
      const meta: VersionMeta | undefined = versions.find((v) => v.n === n);
      const code = codeData?.code ?? cachedVer?.code ?? "";
      const files = codeData?.files ?? cachedVer?.files;
      const compile_ms = codeData?.compile_ms ?? meta?.compile_ms ?? cachedVer?.compile_ms;
      if (cachedVer) {
        return {
          ...cachedVer,
          code,
          ...(files ? { files } : {}),
          ...(compile_ms ? { compile_ms } : {}),
        };
      }
      return {
        n,
        parent_n: meta?.parent_n ?? Math.max(0, n - 1),
        route: meta?.route ?? "",
        source_message: meta?.source_message ?? "",
        flagged: meta?.flagged ?? false,
        unverified: meta?.unverified ?? false,
        score: meta?.score ?? [],
        created_at: meta?.created_at ?? "",
        code,
        ...(files ? { files } : {}),
        ...(compile_ms ? { compile_ms } : {}),
        spec: detail?.state?.spec ?? {
          app_name: detail?.project.name ?? "",
          summary: "",
          features: [],
          data: [],
          testids: {},
          ui: { layout: "", style: "" },
          acceptance_checks: [],
        },
        report: {
          load: {
            first_error: null,
            error_count: 0,
            blank: false,
            visible_chars: 0,
            missing_testids: [],
            harness_error: null,
          },
          checks: [],
          ms: meta?.ms ?? 0,
        },
      };
    },
    [codeCache, versionCache, versions, detail]
  );

  const selectedCodeVersion = useMemo(
    () => buildCodeVersion(selectedVersionN),
    [buildCodeVersion, selectedVersionN]
  );
  const prevCodeVersion = useMemo(
    () => buildCodeVersion(prevVersionN),
    [buildCodeVersion, prevVersionN]
  );

  // Desktop horizontal splitter drag
  useEffect(() => {
    function onMove(e: PointerEvent) {
      if (!draggingRef.current) return;
      const clamped = Math.min(Math.max(e.clientX, 320), Math.min(580, window.innerWidth - 420));
      setLeftWidth(clamped);
    }
    function onUp() {
      draggingRef.current = false;
      document.body.style.cursor = "";
      document.body.style.userSelect = "";
    }
    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
    return () => {
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
    };
  }, []);

  const runs = useMemo(() => buildTimeline(events), [events]);
  const latestRun = runs.length > 0 ? runs[runs.length - 1] : null;
  const timelineActiveRunId =
    latestRun?.status === "running" && !terminalRunIdsRef.current.has(latestRun.runId)
      ? latestRun.runId
      : null;
  const activeRunId = localActiveRun?.run_id ?? timelineActiveRunId;
  const isRunning = activeRunId !== null;
  const stopping = isRunning && stoppingRunId === activeRunId;
  const latestRunStopped = !isRunning && latestRun?.status === "stopped";

  useEffect(() => {
    const name = detail?.project.name;
    if (!name) return;
    document.title = `${name} · AppKitchen`;
    return () => {
      document.title = "AppKitchen";
    };
  }, [detail?.project.name]);

  // Signing in/out changes who the backend sees as owner. Re-check access to this project:
  // if it was imported it keeps working (and the stream reconnects with the session cookie);
  // if import was declined the guest project is no longer ours, so go home instead of
  // leaving a stale workspace that fails every request.
  const lastAuthUserIdRef = useRef<string | null | undefined>(undefined);
  useEffect(() => {
    if (authLoading || !projectId) return;
    const prev = lastAuthUserIdRef.current;
    lastAuthUserIdRef.current = authUserId;
    if (prev === undefined || prev === authUserId) return;
    let active = true;
    api
      .getProject(projectId)
      .then(() => {
        if (!active) return;
        void loadProject({ silent: true });
        setSseReconnectNonce((n) => n + 1);
      })
      .catch((err) => {
        if (!active) return;
        if (err instanceof ApiError && [401, 403, 404].includes(err.status)) {
          notify(
            authUserId
              ? "这个游客项目没有导入到当前账号，已返回工作台"
              : "已退出登录，该项目属于你的账号，已返回首页",
            "info"
          );
          navigate("/", { replace: true });
          return;
        }
        void loadProject({ silent: true });
      });
    return () => {
      active = false;
    };
  }, [authLoading, authUserId, projectId, loadProject, navigate, notify]);

  const basePendingPlan: PendingPlan | null = useMemo(() => {
    if (isRunning) return null;
    if (detail?.state?.pending_plan) return detail.state.pending_plan;
    if (latestRun?.status === "waiting_user" && latestRun.proposedPlan) {
      return {
        run_id: latestRun.proposedPlan.runId,
        original_message: latestRun.proposedPlan.originalMessage ?? latestRun.userMessage,
        spec: latestRun.proposedPlan.spec,
        plain_checks: latestRun.proposedPlan.plainChecks,
        ...(latestRun.proposedPlan.swatch ? { swatch: latestRun.proposedPlan.swatch } : {}),
        created_at: latestRun.proposedPlan.ts,
      };
    }
    return null;
  }, [isRunning, detail?.state?.pending_plan, latestRun]);

  // Live-overlay concept SSE events (concepts_ready / concept_image_ready / concept_image_failed)
  // onto the hydrated plan; the same replay restores image states after a page reload.
  const activePendingPlan: PendingPlan | null = useMemo(
    () => (basePendingPlan ? applyConceptEvents(basePendingPlan, events) : null),
    [basePendingPlan, events]
  );

  useEffect(() => {
    if (!activePendingPlan) {
      setPlanDraft(null);
      return;
    }
    const runId = activePendingPlan.run_id;
    // Drafts saved for any other (replaced) plan run are stale; keep only this run's.
    clearPlanDrafts(projectId, runId);
    setPlanDraft((prev) =>
      prev && prev.runId === runId
        ? prev
        : loadPlanDraft(projectId, runId) ?? createInitialPlanDraft(runId, activePendingPlan.spec)
    );
  }, [activePendingPlan, projectId]);

  const handlePlanDraftChange = useCallback(
    (next: PlanDraftState) => {
      setPlanDraft(next);
      savePlanDraft(projectId, next);
    },
    [projectId]
  );

  const followState = useMemo(
    () => deriveFollowState(latestRun, detail?.state?.spec ?? null, undefined, activePendingPlan),
    [latestRun, detail?.state?.spec, activePendingPlan]
  );

  const isWaitingPlanApproval = Boolean(activePendingPlan) && !isRunning;

  // Derive which agent is currently active (for top-bar stacked avatar highlight)
  const activeAgent = useMemo(() => {
    if (!isRunning || !latestRun) return null;
    for (let i = latestRun.blocks.length - 1; i >= 0; i--) {
      const b = latestRun.blocks[i];
      if (b.kind === "agent" && b.status === "running") {
        return b.agent;
      }
    }
    if (followState.phase === "code") return "engineer";
    if (followState.phase === "verify") return "verifier";
    if (followState.phase === "spec") return "planner";
    return "leader";
  }, [isRunning, latestRun, followState.phase]);

  const sortedVersions = useMemo(
    () => [...versions].sort((a, b) => b.n - a.n),
    [versions]
  );
  const latestVersionN = sortedVersions[0]?.n ?? 0;
  // A commit event can reach the preview before the matching project snapshot.
  const currentVersionN = Math.max(
    detail?.state?.current?.n ?? 0,
    latestVersionN,
    latestRun?.committedVersion ?? 0
  );
  const isHistoricalPreview = selectedVersionN !== null && selectedVersionN !== currentVersionN;

  // Determine whether Follow Agent is actively showing spec/code/verify right-hand canvas
  const followShowingCanvas = Boolean(
    inspectedSpec ||
      (followAgent && (isRunning || isWaitingPlanApproval) && followState.phase !== "preview")
  );

  const handleDbMutated = useCallback(() => {
    setDataRefreshNonce((n) => n + 1);
  }, []);

  const handleDataTabMutated = useCallback(() => {
    setPreviewRefreshNonce((n) => n + 1);
  }, []);

  function handleSelectTab(tab: WorkspaceTabKey) {
    setInspectedSpec(null);
    setActiveTab(tab);
    if ((isRunning || isWaitingPlanApproval) && followAgent) {
      setFollowAgent(false);
    }
  }

  function handleToggleFollow() {
    setInspectedSpec(null);
    setFollowAgent((prev) => {
      const next = !prev;
      if (next && followState.phase === "preview") {
        setActiveTab("preview");
      }
      return next;
    });
  }

  function handleResumeFollow() {
    setInspectedSpec(null);
    setFollowAgent(true);
    if (followState.phase === "preview") {
      setActiveTab("preview");
    }
  }

  async function handleStop() {
    if (!projectId || !activeRunId || stopping) return;
    const projectGen = projectGenRef.current;
    const attempt = ++stopAttemptRef.current;
    setStoppingRunId(activeRunId);
    try {
      await api.stopRun(projectId);
    } catch (err) {
      if (
        projectGenRef.current !== projectGen ||
        stopAttemptRef.current !== attempt ||
        terminalRunIdsRef.current.has(activeRunId)
      ) return;
      setStoppingRunId((prev) => (prev === activeRunId ? null : prev));
      notify(err instanceof Error ? err.message : "停止失败", "error");
    }
  }

  async function handleSendChat() {
    const text = draft.trim();
    if (!text || isRunning || sending) return;
    const draftPageGeneration = getComposerDraftPageGeneration();
    saveComposerDraft(projectId, "");
    const ok = await startRun({
      message: text,
      source: "chat",
      ...buildRunFlags({
        planGate,
        isWaitingPlanApproval,
        hasVersions: versions.length > 0,
        autoPlan: shouldAutoPlan(),
      }),
    });
    if (!ok) restoreComposerDraft(projectId, draft, draftPageGeneration);
  }

  function handleComposerKeyDown(e: React.KeyboardEvent<HTMLTextAreaElement>) {
    if (
      e.key === "Enter" &&
      !e.shiftKey &&
      !isRunning &&
      !isComposingRef.current &&
      !e.nativeEvent.isComposing &&
      e.nativeEvent.keyCode !== 229
    ) {
      e.preventDefault();
      void handleSendChat();
    }
  }

  async function handleSelectChip(chip: Suggestion) {
    if (isRunning || sending) return;
    await startRun({
      message: chip.label,
      source: "chip",
      chip,
    });
  }

  async function handleSubmitClarify(answers: Record<string, number>) {
    if (isRunning || sending) return;
    await startRun({
      source: "clarify_answer",
      clarify_answers: answers,
      ...buildRunFlags({
        planGate,
        hasVersions: versions.length > 0,
        autoPlan: shouldAutoPlan(),
      }),
    });
  }

  async function handleApprovePlan(submission: PlanApprovalSubmission) {
    if (isRunning || sending) return;
    const planRunId = submission.plan_run_id || activePendingPlan?.run_id || "";
    const baseSpec = activePendingPlan?.spec ?? null;
    const planConcepts = activePendingPlan?.concepts;
    const ok = await startRun({
      source: "plan_approve",
      ...(planRunId ? { plan_run_id: planRunId } : {}),
      ...(submission.edited_features && submission.edited_features.length > 0
        ? { edited_features: submission.edited_features }
        : {}),
      ...(submission.theme_preset ? { theme_preset: submission.theme_preset } : {}),
      ...(submission.theme_radius ? { theme_radius: submission.theme_radius } : {}),
      ...(submission.theme_font ? { theme_font: submission.theme_font } : {}),
      ...(submission.theme_density ? { theme_density: submission.theme_density } : {}),
      ...(submission.concept_id ? { concept_id: submission.concept_id } : {}),
      ...(submission.message ? { message: submission.message } : {}),
    });
    if (ok && planRunId) {
      clearPlanDrafts(projectId);
    }
    if (ok && planRunId && baseSpec) {
      const mergedSpec = applySubmissionToSpec(baseSpec, submission, planConcepts);
      setApprovedPlanSpecs((prev) => ({ ...prev, [planRunId]: mergedSpec }));
    }
  }

  async function handleFixError(err: ProbeError) {
    if (isRunning || sending || isHistoricalPreview) return;
    const message =
      err.kind === "compile"
        ? `修复编译/加载失败并补全缺失文件：${err.msg}`
        : `修复预览报错：${err.msg}`;
    await startRun({
      message,
      source: "fix",
      fix_error: err,
    });
  }

  async function handleRename(name: string) {
    if (!projectId) return;
    try {
      const { project } = await api.renameProject(projectId, name);
      setDetail((prev) => (prev ? { ...prev, project } : prev));
      notify("名称已更新", "success");
    } catch (err) {
      notify(err instanceof Error ? err.message : "重命名失败", "error");
    }
  }

  async function handleCloneCurrent() {
    if (!detail) return;
    try {
      const { project } = await api.cloneProject(
        detail.project.id,
        `${detail.project.name}（副本）`
      );
      notify("已复制为新项目", "success");
      navigate(`/p/${project.id}`);
    } catch (err) {
      notify(err instanceof Error ? err.message : "复制项目失败", "error");
    }
  }

  async function handleExportCurrentCode() {
    if (!selectedVersionN || !detail || !projectId) return;
    const reqProjectId = projectId;
    const reqVersionN = selectedVersionN;
    const reqProjectName = detail.project.name;
    const reqEngine = detail.project.engine;
    const reqProjectGen = projectGenRef.current;

    const hasCachedCodeEntry = Boolean(codeCache[reqVersionN]);
    const cachedCode = codeCache[reqVersionN]?.code ?? versionCache[reqVersionN]?.code ?? "";
    let exportResult: { html: string; mode: "offline" | "raw_source"; exportError?: string };
    try {
      exportResult = await resolveExportableHtmlResult({
        projectId: reqProjectId,
        versionN: reqVersionN,
        engine: reqEngine,
        cachedCode,
        hasCachedCodeEntry,
        fetchVersionCode: async () => {
          const res = await api.getVersionCode(reqProjectId, reqVersionN);
          if (
            projectGenRef.current === reqProjectGen &&
            activeProjectIdRef.current === reqProjectId
          ) {
            setCodeCache((prev) => ({ ...prev, [reqVersionN]: res }));
          }
          return res;
        },
      });
    } catch (err) {
      notify(err instanceof Error ? err.message : "导出代码失败", "error");
      return;
    }
    if (!exportResult.html.trim()) {
      notify("当前版本暂无可导出代码", "error");
      return;
    }
    const blob = new Blob([exportResult.html], { type: "text/html;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    const safeName = (reqProjectName || "appkitchen-app").replace(/[^\w\u4e00-\u9fa5-]+/g, "_");
    const fileName = `${safeName}-v${reqVersionN}.html`;
    a.href = url;
    a.download = fileName;
    a.click();
    URL.revokeObjectURL(url);
    if (exportResult.mode === "raw_source") {
      notify(
        `离线导出失败（${exportResult.exportError || "服务异常"}），已下载源码 ${fileName}`,
        "info"
      );
    } else {
      notify(`已导出 ${fileName}`, "success");
    }
  }

  function handleReconnectSse() {
    lastSseActivityRef.current = Date.now();
    lastWatchdogPollRef.current = 0;
    setSseDisconnected(null);
    setSseReconnectNonce((n) => n + 1);
    void loadProject({ silent: true });
  }

  async function handleCopyPublishUrl() {
    if (!detail?.project.publish_slug) return;
    const baseOrigin = normalizeBaseOrigin(publicBaseUrl, window.location.origin);
    const url = resolvePublishUrl(baseOrigin, detail.project.publish_slug);
    try {
      await navigator.clipboard.writeText(url);
      notify("公开链接已复制", "success");
    } catch {
      notify("复制失败", "error");
    }
  }

  async function handleRestoreVersion(n: number) {
    if (!projectId) return;
    try {
      const { version } = await api.restoreVersion(projectId, n);
      setRestoreItems((prev) => [
        ...prev.filter((item) => item.versionN !== version.n),
        {
          versionN: version.n,
          fromVersionN: n,
          createdAt: version.created_at || new Date().toISOString(),
        },
      ]);
      notify(`已恢复 v${n} → 生成 v${version.n}`, "success");
      await loadProject({ selectLatest: true, silent: true });
      setSelectedVersionN(version.n);
      setInspectedSpec(null);
      setActiveTab("preview");
    } catch (err) {
      notify(err instanceof Error ? err.message : "恢复版本失败", "error");
    }
  }

  if (loadingProject && !detail) {
    return (
      <div className="flex h-screen flex-col items-center justify-center bg-[var(--color-surface-0)] text-[var(--color-text-secondary)]">
        <Loader2 className="h-6 w-6 animate-spin text-[var(--color-accent-text)]" aria-hidden="true" />
        <p className="mt-3 text-xs">正在打开工作台…</p>
      </div>
    );
  }

  if (projectError || !detail) {
    return (
      <div className="flex h-screen flex-col items-center justify-center bg-[var(--color-surface-0)] px-6 text-center text-[var(--color-text-primary)]">
        <AlertCircle className="h-9 w-9 text-rose-400" aria-hidden="true" />
        <h1 className="mt-3 text-sm font-medium">
          {projectError || "项目不存在或加载失败"}
        </h1>
        <div className="mt-4 flex items-center gap-2">
          <button
            type="button"
            onClick={() => void loadProject({ selectLatest: true })}
            className="btn-primary h-8 rounded-lg px-3.5 text-xs"
          >
            <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
            重试
          </button>
          <button
            type="button"
            onClick={() => navigate("/")}
            className="btn-secondary h-8 rounded-lg px-3.5 text-xs"
          >
            返回首页
          </button>
        </div>
      </div>
    );
  }

  const isSelectedVersionLoading =
    selectedVersionN !== null && loadingVersionN === selectedVersionN;
  const isSelectedCodeLoading =
    selectedVersionN !== null && loadingCodeN === selectedVersionN;

  return (
    <div className="flex h-screen flex-col overflow-hidden bg-[var(--color-surface-0)] text-[var(--color-text-primary)]">
      {/* Ultra-thin 44px Atoms Studio Top Bar */}
      <WorkspaceHeader
        project={detail.project}
        selectedVersion={selectedVersionMeta}
        latestVersionN={latestVersionN}
        versionsCount={versions.length}
        activeTab={activeTab}
        onSelectTab={handleSelectTab}
        viewport={previewViewport}
        onViewportChange={setPreviewViewport}
        onRefreshPreview={() => setPreviewRefreshNonce((n) => n + 1)}
        canRefreshPreview={Boolean(selectedVersionN)}
        onRename={handleRename}
        onOpenPublish={() => setPublishOpen(true)}
        onCopyPublishUrl={() => void handleCopyPublishUrl()}
        onCloneProject={() => void handleCloneCurrent()}
        onExportCode={() => void handleExportCurrentCode()}
        canExportCode={Boolean(selectedVersionN)}
        onSelectLatest={() => {
          if (latestVersionN > 0) setSelectedVersionN(latestVersionN);
        }}
        isRunning={isRunning}
        followAgent={followAgent}
        followShowingCanvas={followShowingCanvas}
        onToggleFollow={handleToggleFollow}
        activeAgent={activeAgent}
      />

      {/* Main Split Body */}
      <div className="flex min-h-0 flex-1 flex-col lg:flex-row">
        {/* Left Column: Continuous Build Bar + Merged Bubbleless Stream + Docked Neutral Composer */}
        <section className="flex h-[46vh] shrink-0 flex-col border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] lg:h-auto lg:border-r lg:border-b-0">
          <div
            className="flex h-full flex-col lg:w-[var(--left-pane-w)]"
            style={{ "--left-pane-w": `${leftWidth}px` } as React.CSSProperties}
          >
            <StageProgressBar
              latestRun={latestRun}
              isRunning={isRunning}
              activeStartedAt={localActiveRun?.started_at}
              stopping={stopping}
              onStop={() => void handleStop()}
              onResumeFollow={handleResumeFollow}
            />

            {sseDisconnected && (
              <div
                role="status"
                className="flex shrink-0 items-center justify-between gap-2 border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-3.5 py-2 text-xs text-[var(--color-text-secondary)]"
              >
                <span className="flex min-w-0 items-center gap-1.5">
                  <WifiOff
                    className="h-3.5 w-3.5 shrink-0 text-[var(--color-text-muted)]"
                    aria-hidden="true"
                  />
                  <span className="truncate">{sseDisconnected.message}</span>
                </span>
                <div className="flex shrink-0 items-center gap-1.5">
                  <button
                    type="button"
                    onClick={handleReconnectSse}
                    className="inline-flex items-center gap-1 rounded-md border border-[var(--color-border-strong)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[11px] font-medium text-[var(--color-text-primary)] transition-colors hover:bg-[var(--color-surface-3)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
                  >
                    <RefreshCw className="h-3 w-3" aria-hidden="true" />
                    重新连接
                  </button>
                  {sseDisconnected.reason === "fatal_http" && (
                    <button
                      type="button"
                      onClick={() => navigate("/")}
                      className="rounded-md px-1.5 py-0.5 text-[11px] text-[var(--color-text-muted)] transition-colors hover:bg-[var(--color-surface-2)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
                    >
                      返回首页
                    </button>
                  )}
                </div>
              </div>
            )}

            <EventTimeline
              runs={runs}
              versions={versions}
              restoreItems={restoreItems}
              pendingClarify={detail.state?.pending_clarify ?? null}
              pendingPlan={activePendingPlan}
              planDraft={planDraft}
              approvedPlanSpecs={approvedPlanSpecs}
              currentSpec={detail.state?.spec ?? null}
              onPlanDraftChange={handlePlanDraftChange}
              onApprovePlan={(sub) => void handleApprovePlan(sub)}
              approvingPlan={sending}
              isRunning={isRunning}
              onSelectVersion={(n, tab) => {
                setSelectedVersionN(n);
                setInspectedSpec(null);
                if (tab) {
                  setActiveTab(tab);
                  if (isRunning || isWaitingPlanApproval) setFollowAgent(false);
                }
              }}
              onSelectChip={(chip) => void handleSelectChip(chip)}
              onSubmitClarify={(answers) => void handleSubmitClarify(answers)}
              onRetryPrompt={(msg) => {
                void startRun({
                  message: msg,
                  source: "chat",
                  ...buildRunFlags({
                    planGate,
                    isWaitingPlanApproval,
                    hasVersions: versions.length > 0,
                    autoPlan: shouldAutoPlan(),
                  }),
                });
              }}
              onInspectSpec={(spec, diff) => setInspectedSpec({ spec, diff })}
              onResumeFollow={handleResumeFollow}
            />

            {/* Docked Neutral Carbon Composer (Subtle white focus border, white circular send button) */}
            <div className="shrink-0 border-t border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-3">
              <QuotaBadge
                quota={quota}
                user={authUser}
                siteInfo={siteInfo}
                onOpenAuth={() =>
                  openAuthModal({
                    mode: siteInfo?.registration_mode === "closed" ? "login" : "register",
                    contextLabel:
                      siteInfo?.registration_mode === "closed"
                        ? `登录后每天可获 ${siteInfo?.daily_credit_quota ?? 100} 积分，当前游客项目将自动保存到账号`
                        : `注册即得每天 ${siteInfo?.daily_credit_quota ?? 100} 积分，当前游客项目将自动保存到账号`,
                    defaultClaimGuest: true,
                  })
                }
                compact
                mode="guidance"
                className="mb-2"
              />
              <div className="rounded-[20px] border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] p-2.5 transition-colors focus-within:border-[var(--color-border-focus)]">
                <textarea
                  name="workspacePrompt"
                  aria-label="继续对话或修改应用"
                  aria-describedby={isRunning ? "workspace-composer-hint" : undefined}
                  autoComplete="off"
                  value={draft}
                  onChange={(e) => saveComposerDraft(projectId, e.target.value)}
                  onKeyDown={handleComposerKeyDown}
                  onCompositionStart={() => {
                    isComposingRef.current = true;
                  }}
                  onCompositionEnd={() => {
                    isComposingRef.current = false;
                  }}
                  rows={2}
                  disabled={sending && !isRunning}
                  placeholder={
                    isRunning
                      ? "有不同的想法？请在此输入…"
                      : isWaitingPlanApproval
                        ? "如需大幅调整计划，在此输入修改意见，或点右侧「批准并开始构建」…"
                        : detail.state?.pending_clarify
                          ? "点选上方选项，或在此补充说明…"
                          : "有不同的想法？请在此输入…"
                  }
                  className="w-full resize-none bg-transparent px-1 py-0.5 text-[13.5px] leading-relaxed text-[var(--color-text-primary)] placeholder:text-[var(--color-text-muted)] focus:outline-none disabled:cursor-not-allowed disabled:opacity-50"
                />
                {isRunning && (
                  <p id="workspace-composer-hint" className="px-1 text-[11px] text-[var(--color-text-muted)]">
                    构建中，可先写下想法，完成后发送
                  </p>
                )}
                <div className="mt-1.5 flex items-center justify-between gap-2 px-0.5">
                  <div className="flex min-w-0 items-center gap-2">
                    {!isRunning && (
                      <span className="shrink-0 text-[11px] text-[var(--color-text-muted)]">
                        Enter 发送
                      </span>
                    )}
                    {versions.length === 0 && !isWaitingPlanApproval && (
                      <button
                        type="button"
                        role="switch"
                        aria-checked={planGate}
                        disabled={isRunning || sending}
                        onClick={() => setPlanGate((prev) => !prev)}
                        className={`inline-flex shrink-0 items-center gap-1 rounded-full border px-2 py-0.5 text-[10.5px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:opacity-50 ${
                          planGate
                            ? "border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                            : "border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] text-[var(--color-text-muted)] hover:border-[var(--color-border-strong)] hover:text-[var(--color-text-secondary)]"
                        }`}
                      >
                        <ClipboardCheck className="h-3 w-3" aria-hidden="true" />
                        先看计划
                      </button>
                    )}
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    <QuotaBadge
                      quota={quota}
                      user={authUser}
                      siteInfo={siteInfo}
                      compact
                      mode="pill"
                    />
                    <button
                      type="button"
                      disabled={!draft.trim() || isRunning || sending}
                      onClick={() => void handleSendChat()}
                      aria-label="发送消息"
                      className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-white text-[#161616] transition-colors hover:bg-neutral-200 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/60 disabled:cursor-not-allowed disabled:bg-[var(--color-surface-3)] disabled:text-[var(--color-text-muted)]"
                    >
                      {sending ? (
                        <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                      ) : (
                        <ArrowUp className="h-3.5 w-3.5" strokeWidth={2.4} aria-hidden="true" />
                      )}
                    </button>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </section>

        {/* Desktop Draggable Splitter (pointer + keyboard accessible) */}
        <div
          role="separator"
          tabIndex={0}
          aria-orientation="vertical"
          aria-label="调整左右面板宽度"
          aria-valuemin={320}
          aria-valuemax={580}
          aria-valuenow={leftWidth}
          onKeyDown={(e) => {
            if (e.key === "ArrowLeft") {
              e.preventDefault();
              setLeftWidth((w) => Math.max(320, w - 24));
            } else if (e.key === "ArrowRight") {
              e.preventDefault();
              setLeftWidth((w) => Math.min(580, w + 24));
            }
          }}
          onPointerDown={() => {
            draggingRef.current = true;
            document.body.style.cursor = "col-resize";
            document.body.style.userSelect = "none";
          }}
          className="hidden w-1 shrink-0 cursor-col-resize bg-[var(--color-surface-0)] transition-colors hover:bg-[var(--color-accent)]/60 focus-visible:bg-[var(--color-accent)] focus-visible:outline-none lg:block"
          title="拖拽或按左右方向键调整宽度"
        />

        {/* Right Column: Follow Agent Live Canvas or Selected Tab */}
        <section className="flex min-h-0 min-w-0 flex-1 flex-col bg-[var(--color-surface-0)]">
          <div className="min-h-0 flex-1 overflow-hidden">
            {inspectedSpec ? (
              <FollowAgentCanvas
                followState={{
                  ...followState,
                  phase: "spec",
                  spec: inspectedSpec.spec,
                  specDiff: inspectedSpec.diff,
                  specReady: true,
                }}
                isRunning={isRunning}
                inspectMode
                onExitInspect={() => setInspectedSpec(null)}
              />
            ) : followAgent && (isRunning || isWaitingPlanApproval) && followState.phase !== "preview" ? (
              <FollowAgentCanvas
                followState={followState}
                isRunning={isRunning}
                pendingPlan={isWaitingPlanApproval ? activePendingPlan : null}
                planDraft={planDraft}
                onPlanDraftChange={handlePlanDraftChange}
                onApprovePlan={(sub) => void handleApprovePlan(sub)}
                approvingPlan={sending}
              />
            ) : (
              <>
                {activeTab === "preview" && (
                  <PreviewTab
                    projectId={projectId}
                    versionN={selectedVersionN}
                    isHistorical={isHistoricalPreview}
                    viewport={previewViewport}
                    refreshNonce={previewRefreshNonce}
                    isRunning={isRunning}
                    runId={activeRunId ?? latestRun?.runId ?? null}
                    stopped={latestRunStopped}
                    followActive={followAgent}
                    onFixError={(err) => void handleFixError(err)}
                    onDbMutated={handleDbMutated}
                  />
                )}

                {activeTab === "code" && (
                  <CodeTab
                    projectId={projectId}
                    projectName={detail.project.name}
                    projectEngine={detail.project.engine}
                    version={selectedCodeVersion}
                    prevVersion={prevCodeVersion}
                    loading={isSelectedCodeLoading}
                    loadingPrev={prevVersionN !== null && loadingCodeN === prevVersionN}
                    openDiffNonce={codeDiffNonce}
                  />
                )}

                {activeTab === "data" && (
                  <DataTab
                    projectId={projectId}
                    publishSlug={detail.project.publish_slug}
                    refreshNonce={dataRefreshNonce}
                    onDbMutated={handleDataTabMutated}
                  />
                )}

                {activeTab === "versions" && (
                  <VersionsTab
                    projectId={projectId}
                    versions={versions}
                    selectedVersionN={selectedVersionN}
                    publishedVersionN={detail.project.published_version_n}
                    isRunning={isRunning}
                    onSelectVersion={(n, tab, options) => {
                      setSelectedVersionN(n);
                      setInspectedSpec(null);
                      if (tab) setActiveTab(tab);
                      if (options?.openDiff) {
                        setCodeDiffNonce((c) => c + 1);
                      }
                    }}
                    onRestoreVersion={handleRestoreVersion}
                  />
                )}

                {activeTab === "report" && (
                  <ReportTab
                    projectId={projectId}
                    version={selectedVersion}
                    loading={isSelectedVersionLoading}
                  />
                )}
              </>
            )}
          </div>
        </section>
      </div>

      {/* Publish Modal */}
      <PublishModal
        open={publishOpen}
        onClose={() => setPublishOpen(false)}
        project={detail.project}
        versions={sortedVersions}
        selectedVersionN={selectedVersionN}
        versionCache={versionCache}
        currentVersion={detail.state?.current ?? null}
        publicBaseUrl={publicBaseUrl}
        onPublishedChange={() => loadProject({ silent: true })}
      />
    </div>
  );
}
