import { useEffect, useRef, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { Badge, Button, Card, EmptyState, ErrorBanner, Loading, Table, formatRelative } from "@usie/design-system";
import { api } from "../api";
import { useCan } from "../auth";
import { useAsync } from "../hooks";
import { PageHeader } from "../App";
import { useDocumentTitle } from "../components/shared";

/** Settings → Integrations: the GitHub App and its linked installations. */
export function Integrations() {
  const status = useAsync(() => api.githubStatus(), []);
  const isAdmin = useCan("admin");
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);

  const connect = async () => {
    setBusy(true);
    setError(null);
    try {
      const { url } = await api.githubConnect();
      window.location.assign(url);
    } catch (err) {
      setError(err);
      setBusy(false);
    }
  };
  const unlink = async (id: number, account: string) => {
    if (!window.confirm(`Disconnect ${account}? Its repositories stay in USIE with their history, but they are not analyzed again until you connect it again. The app stays installed on GitHub; uninstall it there to remove its access.`)) return;
    setError(null);
    try {
      await api.githubUnlink(id);
      status.reload();
    } catch (err) {
      setError(err);
    }
  };

  if (status.error) return <ErrorBanner error={status.error} onRetry={status.reload} />;
  if (!status.data) return <Loading />;
  const s = status.data;
  return (
    <Card title="GitHub" actions={s.configured && isAdmin ? <Button variant="primary" size="sm" busy={busy} onClick={() => void connect()}>Connect a GitHub account</Button> : undefined}>
      <div className="space-y-4 text-sm">
        <p className="text-muted">
          The USIE GitHub App gives read access to the repositories you choose. With it, USIE analyzes private repositories, re-analyzes the
          default branch on every push, and reports on each pull request with a check (pass or fail by the quality gate), annotations on new
          findings and one comment that it keeps up to date.
        </p>
        <ErrorBanner error={error} />
        {!s.configured ? (
          <EmptyState title="The GitHub App is not configured on this installation">
            An operator creates a GitHub App and sets the USIE_GITHUB_* settings and USIE_SECRET_KEY. Private repositories on any host can
            still be added with an access token.
          </EmptyState>
        ) : s.installations.length === 0 ? (
          <EmptyState title="No GitHub account connected">
            {isAdmin ? "Connect an account or organization to choose the repositories USIE can read." : "An administrator can connect a GitHub account."}
          </EmptyState>
        ) : (
          <div className="-mx-4 border-t border-border">
            <Table>
              <thead><tr><th>Account</th><th>Repositories in USIE</th><th>Connected</th><th /></tr></thead>
              <tbody>
                {s.installations.map((i) => (
                  <tr key={i.id}>
                    <td>
                      <span className="font-medium">{i.account_login}</span> <span className="text-xs text-muted">{i.account_type}</span>{" "}
                      {i.suspended_at && <Badge tone="warn">suspended on GitHub</Badge>}
                    </td>
                    <td className="tabular-nums">{i.repositories}</td>
                    <td className="text-xs text-muted">{formatRelative(i.linked_at)}</td>
                    <td className="text-right">
                      {isAdmin && <Button size="sm" variant="ghost" onClick={() => void unlink(i.id, i.account_login)}>Disconnect</Button>}
                    </td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </div>
        )}
        {s.configured && s.installations.length > 0 && (
          <p className="text-xs text-muted">
            Add a repository from <Link className="text-accent hover:underline" to="/repositories">Repositories → Add repository → GitHub</Link>.
            {s.app_url && <> To choose which repositories the app can read, open <a className="text-accent hover:underline" href={s.app_url} target="_blank" rel="noreferrer">the app on GitHub</a>.</>}
          </p>
        )}
      </div>
    </Card>
  );
}

/**
 * GitHub sends the browser here after the app is installed, with the
 * installation id, an OAuth code and the state USIE signed. The server
 * links the installation only if GitHub confirms access with the code.
 */
export function GitHubSetup() {
  useDocumentTitle("Connect GitHub");
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const [result, setResult] = useState<{ ok: true; account: string } | { ok: false; error: unknown } | null>(null);
  const sent = useRef(false);
  const installationId = Number(params.get("installation_id"));
  const code = params.get("code") ?? "";
  const state = params.get("state") ?? "";

  useEffect(() => {
    if (sent.current) return;
    sent.current = true;
    // The code is single use: remove it from the address bar and history.
    window.history.replaceState(window.history.state, "", window.location.pathname);
    if (!installationId || !code || !state) {
      setResult({ ok: false, error: new Error("GitHub did not send the installation details. Check that the app requests user authorization during installation, then connect again.") });
      return;
    }
    api.githubLink({ installation_id: installationId, code, state }).then(
      (r) => setResult({ ok: true, account: r.account_login }),
      (error: unknown) => setResult({ ok: false, error }),
    );
  }, [installationId, code, state]);

  return (
    <>
      <PageHeader title="Connect GitHub" />
      <div className="p-6">
        <Card>
          {!result ? <Loading label="Confirming the installation with GitHub" /> : result.ok ? (
            <div className="space-y-3 text-sm">
              <p className="font-medium text-ok">Connected {result.account}.</p>
              <Button variant="primary" onClick={() => navigate("/repositories")}>Add a repository</Button>
            </div>
          ) : (
            <div className="space-y-3">
              <ErrorBanner error={result.error} />
              <Link className="text-sm text-accent hover:underline" to="/settings?tab=integrations">Back to Integrations</Link>
            </div>
          )}
        </Card>
      </div>
    </>
  );
}
