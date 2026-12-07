import { NextRequest, NextResponse } from "next/server";

// Nonce-based Content Security Policy (LEN-29 finding 7). The Caddyfile
// no longer owns CSP for page responses — a per-request nonce lets us
// drop 'unsafe-inline' from script-src while Next stamps the nonce on
// every framework bundle automatically. Google Identity Services loads
// via @react-oauth/google's dynamic <script> insertion, which
// 'strict-dynamic' trusts because the inserting script is nonced.
// style-src keeps 'unsafe-inline': Emotion (MUI) injects style tags and
// inline styles are a far weaker injection surface than script.
export async function proxy(request: NextRequest) {
  const nonce = Buffer.from(crypto.randomUUID()).toString("base64");
  const isDev = process.env.NODE_ENV === "development";
  // connect-src must allow the GraphQL/session origin — same-origin
  // relative URLs are covered by 'self', but a cross-origin API base URL
  // would be CSP-blocked without it.
  let apiOrigin = "";
  const apiBase = process.env.NEXT_PUBLIC_API_BASE_URL;
  if (apiBase) {
    try {
      apiOrigin = new URL(apiBase).origin;
    } catch {
      apiOrigin = "";
    }
  }
  const cspHeader = `
    default-src 'self';
    script-src 'self' 'nonce-${nonce}' 'strict-dynamic' 'wasm-unsafe-eval'${isDev ? " 'unsafe-eval'" : ""};
    style-src 'self' 'unsafe-inline' https://accounts.google.com/gsi/;
    img-src 'self' data: blob:;
    font-src 'self' data:;
    connect-src 'self' https://accounts.google.com/gsi/ https://huggingface.co https://*.huggingface.co https://*.hf.co https://raw.githubusercontent.com${apiOrigin ? ` ${apiOrigin}` : ""};
    frame-src https://accounts.google.com/gsi/;
    object-src 'none';
    base-uri 'none';
    form-action 'self';
    frame-ancestors 'none'
  `;
  const contentSecurityPolicyHeaderValue = cspHeader
    .replace(/\s{2,}/g, " ")
    .trim();

  const withCsp = (response: NextResponse) => {
    response.headers.set(
      "Content-Security-Policy",
      contentSecurityPolicyHeaderValue
    );
    return response;
  };

  // Apple's web authorization response is a cross-site form POST whenever
  // name/email scope is requested. Browsers cannot read POSTed form fields
  // from a page navigation, so convert them to a fragment-only GET callback
  // here. Fragments are not sent back to this server, keeping the one-shot
  // authorization code out of request URLs and access logs. Apple's `user`
  // field is deliberately not copied: LENA reads the verified identity from
  // the exchanged id_token, and putting personal data in a URL fragment is
  // unnecessary.
  if (
    request.method === "POST" &&
    request.nextUrl.pathname === "/auth/apple/callback"
  ) {
    const callback = new URL(request.url);
    callback.search = "";
    callback.hash = "";
    const forwarded = new URLSearchParams();
    try {
      const form = await request.formData();
      for (const key of ["code", "state", "error"] as const) {
        const value = form.get(key);
        if (typeof value === "string" && value !== "") {
          forwarded.set(key, value);
        }
      }
    } catch {
      // Malformed form bodies become an invalid-response error below.
    }
    if (!forwarded.has("code") && !forwarded.has("error")) {
      forwarded.set("error", "invalid_response");
    }
    callback.hash = forwarded.toString();
    return withCsp(NextResponse.redirect(callback, 303));
  }

  // Next parses the nonce out of the *request* CSP header to stamp it on
  // framework scripts; x-nonce exposes it to Server Components that need
  // to nonce a <Script> manually.
  const requestHeaders = new Headers(request.headers);
  requestHeaders.set("x-nonce", nonce);
  requestHeaders.set(
    "Content-Security-Policy",
    contentSecurityPolicyHeaderValue
  );

  const response = NextResponse.next({
    request: { headers: requestHeaders },
  });
  return withCsp(response);
}

export const config = {
  matcher: [
    // Everything except static assets and prefetches — the CSP belongs
    // on HTML documents, not chunks or data requests.
    {
      source: "/((?!_next/static|_next/image|favicon.ico|icon.svg).*)",
      missing: [
        { type: "header", key: "next-router-prefetch" },
        { type: "header", key: "purpose", value: "prefetch" },
      ],
    },
  ],
};
