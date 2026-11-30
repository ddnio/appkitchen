import { useCallback, useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { useToast } from "../components/Toast";
import { useAuth } from "../contexts/AuthContext";
import type { ProjectEngine, ProjectSummary } from "../types";
import { deriveProjectName } from "../utils/format";

interface GatedActionsOptions {
  /** Hidden dev/eval escape hatch (`?engine=vanilla`). */
  engine?: ProjectEngine;
}

/**
 * "Start building" and "clone" share one rule: logged-in users act immediately; logged-out
 * visitors get the AuthModal (prompt preserved) with a guest-trial escape hatch, so there is
 * never a hard wall and never an ambiguous state.
 */
export function useGatedActions({ engine }: GatedActionsOptions = {}) {
  const navigate = useNavigate();
  const { notify } = useToast();
  const { user, loading, quota, siteInfo, openAuthModal, noteGuestProjectCreated } = useAuth();
  const [creating, setCreating] = useState(false);
  const [cloningId, setCloningId] = useState<string | null>(null);

  const createAndOpen = useCallback(
    async (prompt: string) => {
      setCreating(true);
      try {
        const name = deriveProjectName(prompt);
        const { project } = engine
          ? await api.createProject(name, engine)
          : await api.createProject(name);
        noteGuestProjectCreated();
        navigate(`/p/${project.id}`, { state: { initialPrompt: prompt } });
      } catch (err) {
        notify(err instanceof Error ? err.message : "创建项目失败", "error");
        setCreating(false);
      }
    },
    [engine, navigate, noteGuestProjectCreated, notify]
  );

  const cloneAndOpen = useCallback(
    async (project: Pick<ProjectSummary, "id" | "name">) => {
      setCloningId(project.id);
      try {
        const { project: cloned } = await api.cloneProject(project.id, `${project.name}（副本）`);
        noteGuestProjectCreated();
        notify("已复制为新项目", "success");
        navigate(`/p/${cloned.id}`);
      } catch (err) {
        notify(err instanceof Error ? err.message : "复制项目失败", "error");
        setCloningId(null);
      }
    },
    [navigate, noteGuestProjectCreated, notify]
  );

  // Until /api/auth/me settles we don't know whether to act or show the guest dialog,
  // so the latest click is parked and replayed once auth is known.
  const pendingRef = useRef<(() => void) | null>(null);

  const launchPrompt = useCallback(
    (text: string) => {
      const prompt = text.trim();
      if (!prompt || creating) return;
      if (loading) {
        pendingRef.current = () => launchPromptRef.current(prompt);
        return;
      }
      if (user) {
        void createAndOpen(prompt);
        return;
      }
      const defaultMode = siteInfo?.registration_mode === "closed" ? "login" : "register";
      const guestCanGenerate =
        !(siteInfo && !siteInfo.guest_generation) &&
        !(quota && !quota.unlimited && quota.remaining <= 0);
      openAuthModal({
        mode: defaultMode,
        pendingPrompt: prompt,
        onAuthenticated: () => void createAndOpen(prompt),
        ...(guestCanGenerate ? { onGuestContinue: () => void createAndOpen(prompt) } : {}),
      });
    },
    [createAndOpen, creating, loading, openAuthModal, quota, siteInfo, user]
  );
  const launchPromptRef = useRef(launchPrompt);

  const cloneProject = useCallback(
    (project: Pick<ProjectSummary, "id" | "name">) => {
      if (cloningId) return;
      if (loading) {
        pendingRef.current = () => cloneProjectRef.current(project);
        return;
      }
      if (user) {
        void cloneAndOpen(project);
        return;
      }
      const defaultMode = siteInfo?.registration_mode === "closed" ? "login" : "register";
      const guestCanGenerate =
        !(siteInfo && !siteInfo.guest_generation) &&
        !(quota && !quota.unlimited && quota.remaining <= 0);
      openAuthModal({
        mode: defaultMode,
        contextLabel: `登录后把「${project.name}」复制到你的账号继续修改`,
        ...(guestCanGenerate
          ? {
              guestContinueLabel: "暂不注册，先以游客身份复制一份",
              onGuestContinue: () => void cloneAndOpen(project),
            }
          : {}),
        onAuthenticated: () => void cloneAndOpen(project),
      });
    },
    [cloneAndOpen, cloningId, loading, openAuthModal, quota, siteInfo, user]
  );
  const cloneProjectRef = useRef(cloneProject);

  useEffect(() => {
    launchPromptRef.current = launchPrompt;
    cloneProjectRef.current = cloneProject;
  }, [launchPrompt, cloneProject]);

  useEffect(() => {
    if (loading || !pendingRef.current) return;
    const run = pendingRef.current;
    pendingRef.current = null;
    run();
  }, [loading, launchPrompt, cloneProject]);

  return { launchPrompt, cloneProject, creating, cloningId };
}
