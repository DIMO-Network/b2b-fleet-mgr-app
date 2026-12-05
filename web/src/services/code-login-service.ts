import {
    AccountsError,
    loginWithEmail,
    NoAccountError,
    requestEmailCode,
    type SdkConfig,
    type SessionKeyPair,
} from "@dimo-network/transactions/accounts";

// Email-code sign-in on the accounts service's v2 routes, through @dimo-network/transactions.
//
// The browser calls accounts itself, never through this app's Go API: accounts counts its
// rate limits, its failed-code lock and Turnkey's send limit (3 sends in 3 minutes) by the
// caller's IP, so behind the proxy every user would share one IP and one send limit.
//
// 1. sendCode: POST /api/v2/email-codes {email} sends the code and answers
//    {codeId, encryptionTarget}.
// 2. logIn: the SDK makes a fresh P-256 session key, seals the typed code and the key's
//    public half to Turnkey's enclave (encryptionTarget), and trades the sealed bundle at
//    POST /api/v2/email-codes/verify for a verification token bound to that key.
// 3. It signs the login message with the session key, and POST /api/v2/login/email opens a
//    Turnkey session (OTP_LOGIN_V2) whose API key is the session key itself.
//
// There is no credential bundle: the session key pair stamps Turnkey requests directly
// until the session JWT expires.

/** A session's life when its JWT carries no usable exp: accounts opens 30-minute sessions. */
const FALLBACK_SESSION_MS = 30 * 60 * 1000;

/**
 * Why a code request or sign-in failed:
 * - `invalid_code`: a wrong, expired or used code (401). Ask for the code again.
 * - `no_account`: the code checked out but no account exists for the email (404).
 * - `rate_limited`: too many requests or wrong codes (429); `retryAfterSeconds` from Retry-After.
 * - `needs_support`: a 409 without Retry-After, which accounts makes final (an ambiguous
 *   account, or a Turnkey sub-org with no account record): no retry or new code will sign this
 *   email in, only DIMO support.
 * - `unavailable`: anything else (5xx, a 409 with Retry-After, network or CORS failure, a bad
 *   encryption target).
 */
export type CodeLoginErrorKind = "invalid_code" | "no_account" | "rate_limited" | "needs_support" | "unavailable";

export class CodeLoginError extends Error {
    constructor(
        readonly kind: CodeLoginErrorKind,
        message: string,
        readonly retryAfterSeconds?: number,
    ) {
        super(message);
        this.name = "CodeLoginError";
    }
}

export interface EmailCode {
    codeId: string;
    /** Turnkey's signed encryption target: the code is sealed to it on this device. */
    encryptionTarget: string;
}

export interface CodeLoginSession {
    subOrganizationId: string;
    /** The account's Turnkey wallet (the signer), as accounts answered it. */
    walletAddress: `0x${string}`;
    /** Turnkey's session JWT for `sessionKey`. */
    session: string;
    /** The session's own key: an API key on the account's Turnkey user until `expiresAt`. */
    sessionKey: SessionKeyPair;
    /** When the session ends, in milliseconds since the epoch. */
    expiresAt: number;
}

/**
 * The SDK's errors as the code modal shows them. Only fixed text and the server's message
 * are kept: never `cause`, and never a NoAccountError's proof (it holds the session key).
 */
export function toCodeLoginError(error: unknown): CodeLoginError {
    if (error instanceof CodeLoginError) return error;
    if (error instanceof NoAccountError) {
        return new CodeLoginError("no_account", "accounts has no account for this email");
    }
    if (error instanceof AccountsError) {
        if (error.status === 401) return new CodeLoginError("invalid_code", error.message);
        if (error.status === 404 && error.code === "not_found") {
            return new CodeLoginError("no_account", error.message);
        }
        if (error.status === 429) {
            return new CodeLoginError("rate_limited", error.message, error.retryAfterSeconds);
        }
        // accounts' 409s: final without Retry-After, temporary with one.
        if (error.status === 409 && error.retryAfterSeconds === undefined) {
            return new CodeLoginError("needs_support", error.message);
        }
        return new CodeLoginError("unavailable", error.message);
    }
    // NetworkError (fetch rejected: offline, DNS, CORS), TurnkeyError (an encryption target
    // Turnkey's enclave didn't sign), UsageError and anything unexpected.
    const message = error instanceof Error ? error.message : String(error);
    return new CodeLoginError("unavailable", message);
}

/**
 * The session JWT's exp in milliseconds, read without checking the signature (Turnkey does).
 * A JWT without a readable exp, or one already past by this device's clock (a clock running
 * ahead: the session was just opened), counts accounts' 30 minutes from now.
 */
export function sessionExpiresAt(sessionJwt: string, now: number = Date.now()): number {
    try {
        const payload = sessionJwt.split(".")[1] ?? "";
        const base64 = payload.replace(/-/g, "+").replace(/_/g, "/");
        const padded = base64 + "=".repeat((4 - (base64.length % 4)) % 4);
        const {exp} = JSON.parse(atob(padded)) as {exp?: unknown};
        if (typeof exp === "number" && Number.isFinite(exp) && exp * 1000 > now) {
            return exp * 1000;
        }
    } catch {
        // Not a readable JWT: fall through to accounts' session length.
    }
    return now + FALLBACK_SESSION_MS;
}

export class CodeLoginService {
    private readonly cfg: SdkConfig;

    constructor(accountsApiUrl: string, fetchImpl?: typeof fetch) {
        this.cfg = {
            accountsUrl: accountsApiUrl,
            // requestEmailCode and loginWithEmail read only accountsUrl and fetchImpl.
            dauthUrl: "",
            directoryUrl: "",
            turnkeyParentOrgId: "",
            rpcUrls: {},
            ...(fetchImpl ? {fetchImpl} : {}),
        };
    }

    /** Sends a code to `email`. accounts answers the same whether or not one went out. */
    async sendCode(email: string): Promise<EmailCode> {
        try {
            return await requestEmailCode(this.cfg, {email});
        } catch (error) {
            throw toCodeLoginError(error);
        }
    }

    /** Proves the typed code and opens a Turnkey session for a fresh session key. */
    async logIn(args: {email: string; codeId: string; encryptionTarget: string; code: string}): Promise<CodeLoginSession> {
        try {
            const login = await loginWithEmail(this.cfg, {
                email: args.email,
                codeId: args.codeId,
                encryptionTarget: args.encryptionTarget,
                code: args.code,
            });
            return {
                subOrganizationId: login.subOrganizationId,
                walletAddress: login.walletAddress,
                session: login.session,
                sessionKey: login.sessionKey,
                expiresAt: sessionExpiresAt(login.session),
            };
        } catch (error) {
            throw toCodeLoginError(error);
        }
    }
}
