import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { App } from "./App";
import { AuthProvider } from "./auth";

window.matchMedia = window.matchMedia ?? ((() => ({ matches: false, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia);

const principal = (role: string) => ({ user_id: "u", email: "a@b.test", display_name: "Ada", organization_id: "o", organization_name: "Acme", role, kind: "session" });
const plans = [
  { id: "free", name: "Free", description: "For trying USIE.", members: 3, repositories: 3, ai_tokens_per_day: 50000, pull_request_checks: false, price_configured: false },
  { id: "team", name: "Team", description: "For a team.", members: 25, repositories: 50, ai_tokens_per_day: 1000000, pull_request_checks: true, price_configured: true },
  { id: "business", name: "Business", description: "For several teams.", members: 0, repositories: 500, ai_tokens_per_day: 5000000, pull_request_checks: true, price_configured: false },
];
const freeBilling = {
  enabled: true, plan: plans[0], plans,
  subscription: { plan: "free", status: "", current_period_end: null, cancel_at_period_end: false },
  usage: { members: 2, open_invitations: 1, repositories: 3, ai_tokens_today: 1200 },
};

type Call = { url: string; method: string; body: unknown };
function mock(role: string, routes: (url: string, method: string) => unknown) {
  const calls: Call[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    const method = init?.method ?? "GET";
    calls.push({ url, method, body: init?.body ? JSON.parse(String(init.body)) : undefined });
    let body = routes(url, method);
    if (body === undefined) {
      if (url.endsWith("/auth/me")) body = { principal: principal(role), csrf_token: "t" };
      else if (url.endsWith("/auth/organizations")) body = { organizations: [], current: "o" };
      else if (url.endsWith("/system")) body = { version: "t", signup_allowed: false, features: [], sources: { git: true, upload: true, local: false }, limits: { max_upload_bytes: 1 }, engine: null, email: false };
      else body = {};
    }
    return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
  }));
  return calls;
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const renderAt = (path: string) =>
  render(
    <MemoryRouter initialEntries={[path]}>
      <AuthProvider>
        <App />
      </AuthProvider>
    </MemoryRouter>,
  );

describe("Billing", () => {
  it("shows usage against the plan and starts a checkout for an owner", async () => {
    const assign = vi.fn();
    vi.stubGlobal("location", { ...window.location, assign });
    const calls = mock("owner", (url, method) => {
      if (url.endsWith("/billing") && method === "GET") return freeBilling;
      if (url.endsWith("/billing/checkout")) return { url: "https://checkout.stripe.test/c/1" };
      return undefined;
    });
    renderAt("/settings?tab=billing");
    expect(await screen.findByText("Current plan: Free")).toBeTruthy();
    expect(screen.getByText("3 of 3")).toBeTruthy();
    expect(screen.getByText("1 open invitation(s) count too")).toBeTruthy();
    expect(screen.getByText("Not offered here")).toBeTruthy(); // Business has no price
    fireEvent.click(screen.getByText("Upgrade to Team"));
    await vi.waitFor(() => expect(assign).toHaveBeenCalledWith("https://checkout.stripe.test/c/1"));
    expect(calls.find((c) => c.url.endsWith("/billing/checkout"))!.body).toEqual({ plan: "team" });
  });

  it("shows no plan actions to non-owners and warns about a failed payment", async () => {
    mock("admin", (url) =>
      url.endsWith("/billing")
        ? { ...freeBilling, plan: plans[1], subscription: { plan: "team", status: "past_due", current_period_end: "2026-12-30T00:00:00Z", cancel_at_period_end: false } }
        : undefined,
    );
    renderAt("/settings?tab=billing");
    expect(await screen.findByText("Current plan: Team")).toBeTruthy();
    expect(screen.getByRole("alert").textContent).toContain("The last payment failed");
    expect(screen.queryByText(/Upgrade to/)).toBeNull();
    expect(screen.queryByText("Manage billing")).toBeNull();
    expect(screen.getByText(/Only owners can change the plan/)).toBeTruthy();
  });

  it("says when billing is not enabled", async () => {
    mock("owner", (url) => (url.endsWith("/billing") ? { ...freeBilling, enabled: false, plans: [] } : undefined));
    renderAt("/settings?tab=billing");
    expect(await screen.findByText("Billing is not enabled on this installation")).toBeTruthy();
  });
});
