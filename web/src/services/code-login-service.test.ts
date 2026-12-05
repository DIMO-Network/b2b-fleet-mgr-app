import {describe, expect, it, vi} from "vitest";
import {getPublicKey} from "@turnkey/crypto";
import {uint8ArrayFromHexString, uint8ArrayToHexString} from "@turnkey/encoding";

// Turnkey's enclave signs real encryption targets, so the one sealing call is stubbed: it
// records what it sealed (the code, the target and the session public key) in the bundle.
const seal = vi.hoisted(() =>
    vi.fn(async (code: string, target: string, publicKey: string) => `sealed:${code}:${target}:${publicKey}`),
);
vi.mock("@turnkey/crypto", async (importOriginal) => ({
    ...(await importOriginal<typeof import("@turnkey/crypto")>()),
    encryptOtpCodeToBundle: seal,
}));

import {CodeLoginError, CodeLoginService, sessionExpiresAt, toCodeLoginError} from "./code-login-service.ts";

const ACCOUNTS = "https://accounts.example.test";
const EMAIL = "fleet@example.test";
const CODE_ID = "code-1";
const TARGET = "turnkey-target";
const WALLET = "0x1111111111111111111111111111111111111111";
const SESSION_EXP = 4_102_444_800; // 2100-01-01, in seconds

const b64url = (text: string) => btoa(text).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
const jwt = (payload: Record<string, unknown>) =>
    `${b64url(JSON.stringify({alg: "ES256", typ: "JWT"}))}.${b64url(JSON.stringify(payload))}.signature`;

const json = (status: number, body: unknown, headers: Record<string, string> = {}) =>
    new Response(JSON.stringify(body), {status, headers: {"content-type": "application/json", ...headers}});
const v2Error = (status: number, code: string, message: string, headers: Record<string, string> = {}) =>
    json(status, {error: {code, message}}, headers);

const SESSION = jwt({exp: SESSION_EXP, session_type: "SESSION_TYPE_READ_WRITE"});

interface Call {
    path: string;
    method: string;
    contentType: string | null;
    body: Record<string, unknown>;
}

type Handler = (body: Record<string, unknown>) => Response | Promise<Response>;

// A fake accounts service: answers each path with its handler and records every call in order.
function fakeAccounts(handlers: Record<string, Handler>) {
    const calls: Call[] = [];
    const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = new URL(input instanceof Request ? input.url : String(input));
        const body = init?.body ? JSON.parse(String(init.body)) : {};
        calls.push({
            path: url.pathname,
            method: init?.method ?? "GET",
            contentType: new Headers(init?.headers).get("content-type"),
            body,
        });
        expect(url.origin).toBe(ACCOUNTS);
        const handler = handlers[url.pathname];
        if (!handler) throw new Error(`unexpected call to ${url.pathname}`);
        return handler(body);
    });
    return {calls, service: new CodeLoginService(`${ACCOUNTS}/`, fetchImpl as unknown as typeof fetch)};
}

// The public key the last sealing used: the session key's.
const lastSealedKey = () => seal.mock.calls[seal.mock.calls.length - 1][2];

const verifyOk: Handler = () =>
    json(200, {verificationToken: jwt({id: "token-1", public_key: lastSealedKey()})});

const loginOk: Handler = () =>
    json(200, {
        subOrganizationId: "sub-org-1",
        walletAddress: WALLET,
        did: null,
        session: SESSION,
        emailVerified: true,
        otherCredentials: false,
        hasPasskey: false,
        credentialIds: [],
    });

const sendOk: Handler = () => json(202, {codeId: CODE_ID, encryptionTarget: TARGET});

const logIn = (service: CodeLoginService, code = "123456") =>
    service.logIn({email: EMAIL, codeId: CODE_ID, encryptionTarget: TARGET, code});

async function rejection(promise: Promise<unknown>): Promise<CodeLoginError> {
    const error = await promise.then(
        () => {
            throw new Error("expected a rejection");
        },
        (e: unknown) => e,
    );
    expect(error).toBeInstanceOf(CodeLoginError);
    return error as CodeLoginError;
}

// P-256 ECDSA over SHA-256, r||s, as Turnkey's OTP_LOGIN_V2 checks the client signature.
async function verifiesP256(publicKeyHex: string, signatureHex: string, message: string): Promise<boolean> {
    // Copied into fresh arrays: WebCrypto's types want ArrayBuffer-backed views.
    const key = await crypto.subtle.importKey(
        "raw",
        new Uint8Array(uint8ArrayFromHexString(publicKeyHex)),
        {name: "ECDSA", namedCurve: "P-256"},
        false,
        ["verify"],
    );
    return crypto.subtle.verify(
        {name: "ECDSA", hash: "SHA-256"},
        key,
        new Uint8Array(uint8ArrayFromHexString(signatureHex)),
        new TextEncoder().encode(message),
    );
}

describe("CodeLoginService.sendCode", () => {
    it("posts the email to accounts' v2 email-codes route and returns the code id and target", async () => {
        const {calls, service} = fakeAccounts({"/api/v2/email-codes": sendOk});

        await expect(service.sendCode(EMAIL)).resolves.toEqual({codeId: CODE_ID, encryptionTarget: TARGET});

        expect(calls).toEqual([
            {path: "/api/v2/email-codes", method: "POST", contentType: "application/json", body: {email: EMAIL}},
        ]);
    });

    it("maps a 429 to rate_limited with Retry-After", async () => {
        const {service} = fakeAccounts({
            "/api/v2/email-codes": () => v2Error(429, "rate_limited", "too many requests", {"Retry-After": "120"}),
        });

        const error = await rejection(service.sendCode(EMAIL));
        expect(error.kind).toBe("rate_limited");
        expect(error.retryAfterSeconds).toBe(120);
    });

    it("maps a 503 to unavailable", async () => {
        const {service} = fakeAccounts({
            "/api/v2/email-codes": () => v2Error(503, "unavailable", "try again shortly"),
        });

        expect((await rejection(service.sendCode(EMAIL))).kind).toBe("unavailable");
    });

    it("maps a failed fetch (offline, CORS) to unavailable", async () => {
        const fetchImpl = vi.fn(async () => {
            throw new TypeError("Failed to fetch");
        });
        const service = new CodeLoginService(ACCOUNTS, fetchImpl as unknown as typeof fetch);

        expect((await rejection(service.sendCode(EMAIL))).kind).toBe("unavailable");
    });
});

describe("CodeLoginService.logIn", () => {
    it("seals the code with a session key, verifies it, then logs in with that key's signature", async () => {
        const {calls, service} = fakeAccounts({
            "/api/v2/email-codes/verify": verifyOk,
            "/api/v2/login/email": loginOk,
        });

        const login = await logIn(service, "654321");

        // Verify, then login: nothing else, in that order.
        expect(calls.map((c) => `${c.method} ${c.path}`)).toEqual([
            "POST /api/v2/email-codes/verify",
            "POST /api/v2/login/email",
        ]);
        expect(calls.every((c) => c.contentType === "application/json")).toBe(true);

        // The code is sealed on the device, with the session's public key, to accounts' target.
        const sessionPublicKey = lastSealedKey();
        expect(seal).toHaveBeenLastCalledWith("654321", TARGET, sessionPublicKey);
        expect(sessionPublicKey).toMatch(/^0[23][0-9a-f]{64}$/);

        const [verify, loginCall] = calls;
        expect(verify.body).toEqual({
            email: EMAIL,
            codeId: CODE_ID,
            encryptedOtpBundle: `sealed:654321:${TARGET}:${sessionPublicKey}`,
        });

        const verificationToken = jwt({id: "token-1", public_key: sessionPublicKey});
        const message = JSON.stringify({
            login: {publicKey: sessionPublicKey},
            tokenId: "token-1",
            type: "USAGE_TYPE_LOGIN",
        });
        expect(loginCall.body).toEqual({
            email: EMAIL,
            codeId: CODE_ID,
            verificationToken,
            sessionPublicKey,
            clientSignature: {
                publicKey: sessionPublicKey,
                scheme: "CLIENT_SIGNATURE_SCHEME_API_P256",
                message,
                signature: expect.stringMatching(/^[0-9a-f]{128}$/),
            },
        });
        const {signature} = loginCall.body.clientSignature as {signature: string};
        expect(await verifiesP256(sessionPublicKey, signature, message)).toBe(true);

        // The session is for that same key pair, which the app keeps to stamp Turnkey requests.
        expect(login).toEqual({
            subOrganizationId: "sub-org-1",
            walletAddress: WALLET,
            session: SESSION,
            sessionKey: {privateKey: expect.stringMatching(/^[0-9a-f]{64}$/), publicKey: sessionPublicKey},
            expiresAt: SESSION_EXP * 1000,
        });
        const derived = uint8ArrayToHexString(getPublicKey(uint8ArrayFromHexString(login.sessionKey.privateKey), true));
        expect(derived).toBe(sessionPublicKey);
    });

    it("runs the whole flow in order: send, verify, login", async () => {
        const {calls, service} = fakeAccounts({
            "/api/v2/email-codes": sendOk,
            "/api/v2/email-codes/verify": verifyOk,
            "/api/v2/login/email": loginOk,
        });

        const {codeId, encryptionTarget} = await service.sendCode(EMAIL);
        await service.logIn({email: EMAIL, codeId, encryptionTarget, code: "123456"});

        expect(calls.map((c) => c.path)).toEqual([
            "/api/v2/email-codes",
            "/api/v2/email-codes/verify",
            "/api/v2/login/email",
        ]);
    });

    it("makes a fresh session key for every attempt", async () => {
        const {service} = fakeAccounts({
            "/api/v2/email-codes/verify": verifyOk,
            "/api/v2/login/email": loginOk,
        });

        const first = await logIn(service);
        const second = await logIn(service);

        expect(first.sessionKey.publicKey).not.toBe(second.sessionKey.publicKey);
        expect(first.sessionKey.privateKey).not.toBe(second.sessionKey.privateKey);
    });

    it("maps a 401 from verify to invalid_code and stops there", async () => {
        const {calls, service} = fakeAccounts({
            "/api/v2/email-codes/verify": () => v2Error(401, "unauthenticated", "invalid or expired code"),
            "/api/v2/login/email": loginOk,
        });

        expect((await rejection(logIn(service))).kind).toBe("invalid_code");
        expect(calls.map((c) => c.path)).toEqual(["/api/v2/email-codes/verify"]);
    });

    it("maps a 401 from login to invalid_code", async () => {
        const {service} = fakeAccounts({
            "/api/v2/email-codes/verify": verifyOk,
            "/api/v2/login/email": () => v2Error(401, "unauthenticated", "invalid or expired code"),
        });

        expect((await rejection(logIn(service))).kind).toBe("invalid_code");
    });

    it("maps a 404 not_found from login to no_account, without the proof or the key", async () => {
        const {service} = fakeAccounts({
            "/api/v2/email-codes/verify": verifyOk,
            "/api/v2/login/email": () => v2Error(404, "not_found", "no account for this email"),
        });

        const error = await rejection(logIn(service));
        expect(error.kind).toBe("no_account");
        expect(error).not.toHaveProperty("proof");
        expect(error.cause).toBeUndefined();
    });

    it("maps a 429 from verify to rate_limited with Retry-After, and doesn't log in", async () => {
        const {calls, service} = fakeAccounts({
            "/api/v2/email-codes/verify": () =>
                v2Error(429, "rate_limited", "too many wrong codes", {"Retry-After": "3600"}),
            "/api/v2/login/email": loginOk,
        });

        const error = await rejection(logIn(service));
        expect(error.kind).toBe("rate_limited");
        expect(error.retryAfterSeconds).toBe(3600);
        expect(calls.map((c) => c.path)).toEqual(["/api/v2/email-codes/verify"]);
    });

    it("maps a 429 from login to rate_limited", async () => {
        const {service} = fakeAccounts({
            "/api/v2/email-codes/verify": verifyOk,
            "/api/v2/login/email": () => v2Error(429, "rate_limited", "too many requests", {"Retry-After": "30"}),
        });

        const error = await rejection(logIn(service));
        expect(error.kind).toBe("rate_limited");
        expect(error.retryAfterSeconds).toBe(30);
    });

    it("maps a 503 from login to unavailable", async () => {
        const {service} = fakeAccounts({
            "/api/v2/email-codes/verify": verifyOk,
            "/api/v2/login/email": () => v2Error(503, "unavailable", "try again shortly"),
        });

        expect((await rejection(logIn(service))).kind).toBe("unavailable");
    });

    // accounts' 409 without Retry-After is final: the same request never succeeds, so
    // "try again" would be wrong. Only support can sign this email in.
    it("maps login's final 409 (no Retry-After) to needs_support", async () => {
        const {service} = fakeAccounts({
            "/api/v2/email-codes/verify": verifyOk,
            "/api/v2/login/email": () => v2Error(409, "conflict", "this account needs support to sign in"),
        });

        const error = await rejection(logIn(service));
        expect(error.kind).toBe("needs_support");
        expect(error.retryAfterSeconds).toBeUndefined();
    });

    it("maps login's final 409 for an ambiguous account to needs_support", async () => {
        const {service} = fakeAccounts({
            "/api/v2/email-codes/verify": verifyOk,
            "/api/v2/login/email": () => v2Error(409, "conflict", "ambiguous account; contact support"),
        });

        expect((await rejection(logIn(service))).kind).toBe("needs_support");
    });

    it("keeps a 409 with Retry-After (temporary) as unavailable", async () => {
        const {service} = fakeAccounts({
            "/api/v2/email-codes/verify": verifyOk,
            "/api/v2/login/email": () => v2Error(409, "conflict", "in progress", {"Retry-After": "3"}),
        });

        expect((await rejection(logIn(service))).kind).toBe("unavailable");
    });

    it("refuses a verification token bound to another key, signing nothing", async () => {
        const otherKey = `02${"ab".repeat(32)}`;
        const {calls, service} = fakeAccounts({
            "/api/v2/email-codes/verify": () =>
                json(200, {verificationToken: jwt({id: "token-1", public_key: otherKey})}),
            "/api/v2/login/email": loginOk,
        });

        expect((await rejection(logIn(service))).kind).toBe("unavailable");
        expect(calls.map((c) => c.path)).toEqual(["/api/v2/email-codes/verify"]);
    });

    it("maps an encryption target Turnkey didn't sign to unavailable, sending nothing", async () => {
        seal.mockRejectedValueOnce(new Error("OTP encryption target bundle signature verification failed"));
        const {calls, service} = fakeAccounts({
            "/api/v2/email-codes/verify": verifyOk,
            "/api/v2/login/email": loginOk,
        });

        expect((await rejection(logIn(service))).kind).toBe("unavailable");
        expect(calls).toEqual([]);
    });
});

describe("toCodeLoginError", () => {
    it("passes a CodeLoginError through", () => {
        const error = new CodeLoginError("invalid_code", "x");
        expect(toCodeLoginError(error)).toBe(error);
    });

    it("maps anything else to unavailable", () => {
        expect(toCodeLoginError("boom").kind).toBe("unavailable");
    });
});

describe("sessionExpiresAt", () => {
    const now = 1_800_000_000_000;

    it("reads the session JWT's exp", () => {
        expect(sessionExpiresAt(jwt({exp: 1_800_000_900}), now)).toBe(1_800_000_900_000);
    });

    it("falls back to 30 minutes without a usable exp", () => {
        expect(sessionExpiresAt(jwt({}), now)).toBe(now + 30 * 60 * 1000);
        expect(sessionExpiresAt("not a jwt", now)).toBe(now + 30 * 60 * 1000);
        expect(sessionExpiresAt(jwt({exp: 1_700_000_000}), now)).toBe(now + 30 * 60 * 1000);
    });
});
