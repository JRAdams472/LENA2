/**
 * @jest-environment node
 */
import { NextRequest } from "next/server";
import { proxy } from "../proxy";

const makeReq = () => new NextRequest("http://localhost/login");

const makeApplePost = (body: string) =>
  new NextRequest("http://localhost/auth/apple/callback", {
    method: "POST",
    headers: { "content-type": "application/x-www-form-urlencoded" },
    body,
  });

const responseCsp = (res: Awaited<ReturnType<typeof proxy>>) =>
  res.headers.get("content-security-policy") ?? "";

describe("proxy CSP", () => {
  it("issues a fresh nonce per request", async () => {
    const a = responseCsp(await proxy(makeReq()));
    const b = responseCsp(await proxy(makeReq()));
    const nonce = (h: string) => /'nonce-([^']+)'/.exec(h)?.[1];
    expect(nonce(a)).toBeTruthy();
    expect(nonce(a)).not.toBe(nonce(b));
  });

  it("drops 'unsafe-inline' from script-src and keeps strict-dynamic", async () => {
    const scriptSrc = responseCsp(await proxy(makeReq()))
      .split(";")
      .map((d) => d.trim())
      .find((d) => d.startsWith("script-src"));
    expect(scriptSrc).toContain("'self'");
    expect(scriptSrc).toContain("'strict-dynamic'");
    expect(scriptSrc).toContain("'wasm-unsafe-eval'");
    expect(scriptSrc).not.toContain("'unsafe-inline'");
  });

  it("keeps 'unsafe-inline' on style-src for Emotion/MUI", async () => {
    const styleSrc = responseCsp(await proxy(makeReq()))
      .split(";")
      .map((d) => d.trim())
      .find((d) => d.startsWith("style-src"));
    expect(styleSrc).toContain("'unsafe-inline'");
  });

  it("carries the rest of the Caddy policy verbatim", async () => {
    const csp = responseCsp(await proxy(makeReq()));
    for (const directive of [
      "default-src 'self'",
      "img-src 'self' data: blob:",
      "font-src 'self' data:",
      "connect-src 'self' https://accounts.google.com/gsi/ https://huggingface.co https://*.huggingface.co https://*.hf.co https://raw.githubusercontent.com",
      "frame-src https://accounts.google.com/gsi/",
      "object-src 'none'",
      "base-uri 'none'",
      "form-action 'self'",
      "frame-ancestors 'none'",
    ]) {
      expect(csp).toContain(directive);
    }
  });

  it("passes the nonce and CSP through request headers for Next to consume", async () => {
    const res = await proxy(makeReq());
    const reqNonce = res.headers.get("x-middleware-request-x-nonce");
    const reqCsp = res.headers.get(
      "x-middleware-request-content-security-policy"
    );
    const resNonce = /'nonce-([^']+)'/.exec(responseCsp(res))?.[1];
    expect(reqNonce).toBe(resNonce);
    expect(reqCsp).toBe(responseCsp(res));
  });
});

describe("apple form_post callback", () => {
  it("converts a POSTed code and state into a fragment-only GET redirect", async () => {
    const res = await proxy(makeApplePost("code=abc&state=st"));
    expect(res.status).toBe(303);
    const location = new URL(res.headers.get("location") ?? "");
    expect(location.origin + location.pathname).toBe(
      "http://localhost/auth/apple/callback"
    );
    expect(location.search).toBe("");
    expect(location.hash).toBe("#code=abc&state=st");
    expect(responseCsp(res)).toContain("default-src 'self'");
  });

  it("does not copy Apple's user payload into the URL", async () => {
    const user = encodeURIComponent('{"name":{"firstName":"Test"}}');
    const res = await proxy(
      makeApplePost(`code=abc&state=st&user=${user}`)
    );
    const location = res.headers.get("location") ?? "";
    expect(location).toContain("#code=abc&state=st");
    expect(location).not.toContain("user=");
    expect(location).not.toContain("Test");
  });

  it("maps malformed POST bodies to an invalid-response fragment error", async () => {
    const res = await proxy(makeApplePost("unexpected=value"));
    expect(res.status).toBe(303);
    expect(res.headers.get("location")).toContain("#error=invalid_response");
  });

  it("does not intercept POSTs to other providers", async () => {
    const req = new NextRequest("http://localhost/auth/discord/callback", {
      method: "POST",
      headers: { "content-type": "application/x-www-form-urlencoded" },
      body: "code=abc&state=st",
    });
    const res = await proxy(req);
    expect(res.status).not.toBe(303);
    expect(res.headers.get("location")).toBeNull();
  });
});
