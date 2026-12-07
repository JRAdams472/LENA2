"use client";

import { Suspense, useCallback, useEffect, useRef, useState } from "react";
import { useParams, useRouter, useSearchParams } from "next/navigation";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import CircularProgress from "@mui/material/CircularProgress";
import Typography from "@mui/material/Typography";
import { useAuth } from "@/app/auth/AuthProvider";
import ApprovalGate from "@/app/components/ApprovalGate";
import { isApiErrorKind } from "@/lib/api";
import {
  isOAuthProvider,
  oauthNonceKey,
  oauthStateKey,
  oauthVerifierKey,
} from "@/lib/oauth";

// OAuth providers redirect here with ?code=...&state=... after
// authorization; the provider segment selects the exchange endpoint.
function OAuthCallback() {
  const router = useRouter();
  const params = useSearchParams();
  const routeParams = useParams<{ provider: string }>();
  const { signInWithProvider, isAuthenticated } = useAuth();
  const [error, setError] = useState<string | null>(null);
  const [gate, setGate] = useState<"pending" | "denied" | null>(null);
  const ranRef = useRef(false);

  const fail = useCallback(
    (msg: string) => void Promise.resolve().then(() => setError(msg)),
    []
  );

  const provider = isOAuthProvider(routeParams.provider)
    ? routeParams.provider
    : null;

  useEffect(() => {
    if (ranRef.current || provider === null) return;
    ranRef.current = true;

    const fragmentParams = new URLSearchParams(window.location.hash.slice(1));
    const responseParams =
      params.has("code") || params.has("error") ? params : fragmentParams;
    if (
      fragmentParams.has("code") ||
      fragmentParams.has("state") ||
      fragmentParams.has("error")
    ) {
      window.history.replaceState(
        null,
        "",
        window.location.pathname + window.location.search
      );
    }

    const code = responseParams.get("code");
    const state = responseParams.get("state");
    const expected = window.sessionStorage.getItem(oauthStateKey(provider));
    const nonce =
      window.sessionStorage.getItem(oauthNonceKey(provider)) ?? undefined;
    const verifier = window.sessionStorage.getItem(oauthVerifierKey(provider));
    window.sessionStorage.removeItem(oauthStateKey(provider));
    window.sessionStorage.removeItem(oauthNonceKey(provider));
    window.sessionStorage.removeItem(oauthVerifierKey(provider));

    if (responseParams.get("error")) {
      fail("Sign-in was cancelled or denied.");
      return;
    }
    if (!code || !state || !expected || state !== expected || !verifier) {
      fail("Invalid sign-in response. Please try again.");
      return;
    }

    signInWithProvider(provider, code, nonce, verifier)
      .then(() => router.push("/member"))
      .catch((e) => {
        if (isApiErrorKind(e, "account_pending")) setGate("pending");
        else if (isApiErrorKind(e, "account_denied")) setGate("denied");
        else setError("Sign-in failed. Please try again.");
      });
  }, [provider, params, signInWithProvider, router, fail]);

  useEffect(() => {
    if (isAuthenticated) router.push("/member");
  }, [isAuthenticated, router]);

  // New accounts land behind the admin-approval barrier — the session
  // exchange itself 403s, so show the gate here rather than an error.
  if (gate) {
    return <ApprovalGate denied={gate === "denied"} />;
  }

  return (
    <Box
      sx={{
        display: "flex",
        flexDirection: "column",
        alignItems: "center",
        justifyContent: "center",
        minHeight: "100vh",
        gap: 2,
      }}
    >
      {error || provider === null ? (
        <>
          <Typography color="error">
            {error ?? "Unknown sign-in provider."}
          </Typography>
          <Button variant="outlined" onClick={() => router.push("/login")}>
            Back to sign in
          </Button>
        </>
      ) : (
        <>
          <CircularProgress />
          <Typography color="text.secondary">Completing sign-in…</Typography>
        </>
      )}
    </Box>
  );
}

export default function OAuthCallbackPage() {
  return (
    <Suspense>
      <OAuthCallback />
    </Suspense>
  );
}
