import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { App } from "./App";
import { AuthProvider } from "./auth";

window.matchMedia = window.matchMedia ?? ((() => ({ matches: false, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia);

const admin = { user_id: "u", email: "a@b.test", display_name: "Ada", organization_id: "o", organization_name: "Acme", role: "admin", kind: "session" };
const installation = { id: 55, account_login: "acme", account_type: "Organization", linked_at: "2026-01-01T00:00:00Z", suspended_at: null, repositories: 0 };

type Call = { url: string; method: string; body: unknown };
function mock(routes: (url: string, method: string) => unknown) {
  const calls: Call[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    const method = init?.method ?? "GET";
    calls.push({ url, method, body: init?.body ? JSON.parse(String(init.body)) : undefined });
    let body = routes(url, method);
    if (body === undefined) {
      if (url.endsWith("/auth/me")) body = { principal: admin, csrf_token: "t" };
      else if (url.endsWith("/auth/organizations")) body = { organizations: [], current: "o" };
      else if (url.endsWith("/system")) body = { version: "t", signup_allowed: false, features: [], sources: { git: true, upload: true, local: false }, limits: { max_upload_bytes: 1 }, engine: null, email: false };
      else if (url.endsWith("/repositories")) body = method === "POST" ? { id: "r9", name: "acme/private", source_kind: "github", latest_version: null } : { repositories: [] };
      else body = {};
    }
    return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
  }));
  return calls;
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

const renderAt = (path: string) =>
  render(
    <MemoryRouter initialEntries={[path]}>
      <AuthProvider>
        <App />
      </AuthProvider>
    </MemoryRouter>,
  );

describe("GitHub integration", () => {
  it("links an installation from GitHub's redirect and removes the code from the address bar", async () => {
    window.history.replaceState(null, "", "/integrations/github/setup?installation_id=55&code=abc&state=signed&setup_action=install");
    const calls = mock((url) => (url.endsWith("/integrations/github/link") ? { installation_id: 55, account_login: "acme" } : undefined));
    renderAt("/integrations/github/setup?installation_id=55&code=abc&state=signed&setup_action=install");
    expect(await screen.findByText("Connected acme.")).toBeTruthy();
    expect(calls.find((c) => c.url.endsWith("/link"))!.body).toEqual({ installation_id: 55, code: "abc", state: "signed" });
    expect(window.location.search).toBe("");
  });

  it("adds a repository from a connected GitHub account", async () => {
    const calls = mock((url) => {
      if (url.endsWith("/integrations/github")) return { configured: true, app_slug: "usie", installations: [installation] };
      if (url.endsWith("/installations/55/repositories")) {
        return { repositories: [
          { id: 1, full_name: "acme/private", private: true, default_branch: "main", html_url: "", archived: false },
          { id: 2, full_name: "acme/old", private: false, default_branch: "main", html_url: "", archived: false, usie_repository_id: "r1" },
        ] };
      }
      return undefined;
    });
    renderAt("/repositories");
    fireEvent.click(await screen.findByRole("button", { name: "Add repository" }));
    const source = await screen.findByLabelText("Source") as HTMLSelectElement;
    await waitFor(() => expect(Array.from(source.options).some((o) => o.value === "github")).toBe(true));
    fireEvent.change(source, { target: { value: "github" } });
    const picker = await screen.findByLabelText("GitHub repository") as HTMLSelectElement;
    await waitFor(() => expect(picker.options.length).toBe(3));
    expect(Array.from(picker.options).find((o) => o.value === "acme/old")!.disabled).toBe(true);
    fireEvent.change(picker, { target: { value: "acme/private" } });
    fireEvent.click(screen.getByRole("button", { name: "Create and analyze" }));
    await waitFor(() => expect(calls.some((c) => c.method === "POST" && c.url.endsWith("/repositories"))).toBe(true));
    expect(calls.find((c) => c.method === "POST" && c.url.endsWith("/repositories"))!.body).toEqual({
      source_kind: "github", github: { installation_id: 55, full_name: "acme/private" },
    });
  });

  it("sends an access token for a private git URL", async () => {
    const calls = mock((url) => (url.endsWith("/integrations/github") ? { configured: false, installations: [] } : undefined));
    renderAt("/repositories");
    fireEvent.click(await screen.findByRole("button", { name: "Add repository" }));
    fireEvent.change(await screen.findByLabelText("Name"), { target: { value: "tool" } });
    fireEvent.change(screen.getByLabelText(/Clone URL/), { target: { value: "https://gitlab.com/team/tool.git" } });
    fireEvent.click(screen.getByLabelText("Private repository (access token)"));
    fireEvent.change(screen.getByLabelText(/^Username/), { target: { value: "oauth2" } });
    fireEvent.change(screen.getByLabelText(/^Access token/), { target: { value: "glpat-secret" } });
    fireEvent.click(screen.getByRole("button", { name: "Create and analyze" }));
    await waitFor(() => expect(calls.some((c) => c.method === "POST" && c.url.endsWith("/repositories"))).toBe(true));
    expect(calls.find((c) => c.method === "POST" && c.url.endsWith("/repositories"))!.body).toMatchObject({
      name: "tool", source_kind: "git", credential: { username: "oauth2", token: "glpat-secret" },
    });
  });
});
