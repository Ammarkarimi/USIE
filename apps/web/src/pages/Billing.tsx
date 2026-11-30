import { useState } from "react";
import { useSearchParams } from "react-router-dom";
import { Badge, Button, Card, EmptyState, ErrorBanner, Loading, Table } from "@usie/design-system";
import type { Billing as BillingState, Plan } from "@usie/sdk";
import { api } from "../api";
import { useCan } from "../auth";
import { useAsync } from "../hooks";

const limit = (n: number) => (n === 0 ? "Unlimited" : n.toLocaleString());
const tokens = (n: number) => (n === 0 ? "Installation budget" : n >= 1_000_000 ? `${n / 1_000_000}M tokens / day` : `${n / 1000}k tokens / day`);

/** Settings → Billing: the plan, usage against its limits, and Stripe. */
export function Billing() {
  const billing = useAsync(() => api.billing(), []);
  const isOwner = useCan("owner");
  const [params] = useSearchParams();
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState<string | null>(null);

  const go = async (what: string, call: () => Promise<{ url: string }>) => {
    setBusy(what);
    setError(null);
    try {
      const { url } = await call();
      window.location.assign(url);
    } catch (err) {
      setError(err);
      setBusy(null);
    }
  };

  if (billing.error) return <ErrorBanner error={billing.error} onRetry={billing.reload} />;
  if (!billing.data) return <Loading />;
  const b = billing.data;
  if (!b.enabled) {
    return (
      <Card title="Billing">
        <EmptyState title="Billing is not enabled on this installation">
          No plan limits apply. An operator enables subscriptions by setting the USIE_STRIPE_* settings.
        </EmptyState>
      </Card>
    );
  }
  const checkout = params.get("checkout");
  const status = b.subscription.status;
  const subscribed = status !== "" && status !== "canceled" && status !== "incomplete_expired";
  return (
    <div className="space-y-6">
      {checkout === "success" && b.plan.id === "free" && (
        <div className="rounded border border-info/40 bg-info/10 p-3 text-sm" role="status">
          Payment received by Stripe. The plan changes when Stripe confirms the subscription, usually within a minute.{" "}
          <button className="underline" onClick={billing.reload}>Refresh</button>
        </div>
      )}
      {status === "past_due" && (
        <div className="rounded border border-warn/40 bg-warn/10 p-3 text-sm" role="alert">
          The last payment failed. Stripe retries it; the plan stays active meanwhile. {isOwner ? "Update the payment method in Manage billing." : "An owner can update the payment method."}
        </div>
      )}
      <ErrorBanner error={error} />
      <Card
        title={<>Current plan: {b.plan.name}</>}
        actions={isOwner && subscribed ? <Button size="sm" busy={busy === "portal"} onClick={() => void go("portal", api.billingPortal)}>Manage billing</Button> : undefined}
      >
        <div className="space-y-3 text-sm">
          <p className="text-muted">{b.plan.description}</p>
          {b.subscription.current_period_end && (
            <p>
              {b.subscription.cancel_at_period_end ? "Ends on " : "Renews on "}
              {new Date(b.subscription.current_period_end).toLocaleDateString()}
              {b.subscription.cancel_at_period_end && <Badge tone="warn">cancels at period end</Badge>}
            </p>
          )}
          <Usage b={b} />
        </div>
      </Card>
      <Card title="Plans" padded={false}>
        <Table>
          <thead>
            <tr><th>Plan</th><th>Members</th><th>Repositories</th><th>AI</th><th>Pull request checks</th><th /></tr>
          </thead>
          <tbody>
            {b.plans.map((p) => (
              <tr key={p.id}>
                <td>
                  <span className="font-medium">{p.name}</span> {p.id === b.plan.id && <Badge tone="accent">current</Badge>}
                  <div className="text-xs text-muted">{p.description}</div>
                </td>
                <td className="tabular-nums">{limit(p.members)}</td>
                <td className="tabular-nums">{limit(p.repositories)}</td>
                <td className="text-xs">{tokens(p.ai_tokens_per_day)}</td>
                <td>{p.pull_request_checks ? "Yes" : "No"}</td>
                <td className="text-right"><PlanAction p={p} current={b.plan.id} subscribed={subscribed} isOwner={isOwner} busy={busy} go={go} /></td>
              </tr>
            ))}
          </tbody>
        </Table>
        <p className="border-t border-border px-4 py-3 text-xs text-muted">
          Payment and invoices are handled by Stripe. Prices are shown on the Stripe checkout page. {!isOwner && "Only owners can change the plan."}
        </p>
      </Card>
    </div>
  );
}

function Usage({ b }: { b: BillingState }) {
  const rows: [string, number, number, string?][] = [
    ["Members", b.usage.members, b.plan.members, b.usage.open_invitations ? `${b.usage.open_invitations} open invitation(s) count too` : undefined],
    ["Repositories", b.usage.repositories, b.plan.repositories],
    ["AI tokens today", b.usage.ai_tokens_today, b.plan.ai_tokens_per_day],
  ];
  return (
    <dl className="grid gap-3 sm:grid-cols-3">
      {rows.map(([label, used, max, hint]) => {
        const over = max > 0 && used >= max;
        return (
          <div key={label} className="rounded border border-border p-3">
            <dt className="text-xs text-muted">{label}</dt>
            <dd className={over ? "font-medium text-warn tabular-nums" : "font-medium tabular-nums"}>
              {used.toLocaleString()} {max > 0 ? `of ${max.toLocaleString()}` : ""}
            </dd>
            {max > 0 && (
              <div className="mt-2 h-1.5 rounded bg-border" aria-hidden>
                <div className={over ? "h-1.5 rounded bg-warn" : "h-1.5 rounded bg-accent"} style={{ width: `${Math.min(100, (used / max) * 100)}%` }} />
              </div>
            )}
            {hint && <p className="mt-1 text-xs text-muted">{hint}</p>}
          </div>
        );
      })}
    </dl>
  );
}

function PlanAction({ p, current, subscribed, isOwner, busy, go }: {
  p: Plan; current: string; subscribed: boolean; isOwner: boolean; busy: string | null; go: (what: string, call: () => Promise<{ url: string }>) => Promise<void>;
}) {
  if (!isOwner || p.id === current || p.id === "free") return null;
  if (subscribed) return <span className="text-xs text-muted">Change in Manage billing</span>;
  if (!p.price_configured) return <span className="text-xs text-muted">Not offered here</span>;
  const id = p.id as "team" | "business";
  return <Button size="sm" variant="primary" busy={busy === id} onClick={() => void go(id, () => api.billingCheckout(id))}>Upgrade to {p.name}</Button>;
}
