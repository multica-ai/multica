"use client";

import { useEffect, useRef, useState } from "react";
import { api } from "@multica/core/api";
import { setLoggedInCookie } from "./auth-cookie";

export function PersonalEntry() {
  const started = useRef(false);
  const [message, setMessage] = useState("正在打开本机工作区");
  useEffect(() => {
    function openWorkspace() {
      const ticket = window.location.hash.slice(1);
      if (started.current && !ticket) return;
      started.current = true;
      window.history.replaceState(null, "", "/login");
      void (async () => {
        if (ticket) {
          const result = await fetch("/auth/personal/open", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ ticket }),
          });
          if (!result.ok) throw new Error();
        }
        const [workspace] = await api.listWorkspaces();
        if (!workspace) throw new Error();
        setLoggedInCookie();
        window.location.replace(`/${encodeURIComponent(workspace.slug)}/issues`);
      })().catch(() => setMessage("请在本机项目目录运行 make personal-open 打开工作区。"));
    }
    openWorkspace();
    window.addEventListener("hashchange", openWorkspace);
    return () => window.removeEventListener("hashchange", openWorkspace);
  }, []);
  return <main className="grid min-h-screen place-items-center"><p role="status">{message}</p></main>;
}
