import {beforeEach, describe, expect, it} from "vitest";
import {vi} from "vitest";

// The SettingsService and ApiService singletons read localStorage and window.location when
// this module graph loads: give them an in-memory store and a non-local hostname.
const items = vi.hoisted(() => {
    const store = new Map<string, string>();
    Object.assign(globalThis, {
        localStorage: {
            getItem: (key: string) => store.get(key) ?? null,
            setItem: (key: string, value: string) => void store.set(key, String(value)),
            removeItem: (key: string) => void store.delete(key),
            clear: () => store.clear(),
        },
        window: {location: {hostname: "fleet.example.test"}},
    });
    return store;
});

import {generateP256KeyPair} from "@turnkey/crypto";
import type {TurnkeyClient} from "@turnkey/http";
import {SigningService} from "./signing-service.ts";
import {SettingsService, type PrivateSettings} from "./settings-service.ts";
import type {CodeLoginSession} from "./code-login-service.ts";

const WALLET = "0x1111111111111111111111111111111111111111";
const EXPIRES_AT = 4_102_444_800_000;

type WithTurnkeyClient = {
    getTurnkeyClient(apiUrl: string, rpId: string, orgId: string, subOrgId: string): Promise<TurnkeyClient | undefined>;
};

function codeLogin(): CodeLoginSession {
    const {privateKey, publicKey} = generateP256KeyPair();
    return {
        subOrganizationId: "sub-org-1",
        walletAddress: WALLET,
        session: "header.payload.signature",
        sessionKey: {privateKey, publicKey},
        expiresAt: EXPIRES_AT,
    };
}

// The X-Stamp header's JSON: {publicKey, scheme, signature}.
function stampOf(stampHeaderValue: string): {publicKey: string; scheme: string} {
    const base64 = stampHeaderValue.replace(/-/g, "+").replace(/_/g, "/");
    return JSON.parse(atob(base64 + "=".repeat((4 - (base64.length % 4)) % 4)));
}

describe("SigningService with an email-code session", () => {
    const service = SigningService.getInstance();

    beforeEach(() => {
        items.clear();
        SettingsService.getInstance().privateSettings = {turnkeyOrgId: "parent-org"} as PrivateSettings;
    });

    it("keeps the session key, session, sub-org and wallet where signing reads them", () => {
        items.set("signingServiceWallet", "0x2222222222222222222222222222222222222222");
        const login = codeLogin();

        service.saveCodeLoginSession(login);

        expect(items.get("signingServiceKey")).toBe(login.sessionKey.privateKey);
        expect(items.get("signingServiceWallet")).toBe(WALLET);
        expect(service.getSession()).toEqual({
            organizationId: {organizationId: "parent-org", subOrganizationId: "sub-org-1"},
            session: {token: login.session, expiresAt: EXPIRES_AT, kind: "session_key"},
        });
    });

    it("stamps Turnkey requests with the session key itself", async () => {
        const login = codeLogin();
        service.saveCodeLoginSession(login);

        const client = await (service as unknown as WithTurnkeyClient)
            .getTurnkeyClient("https://api.turnkey.test", "dimo.org", "parent-org", "sub-org-1");
        const {stamp} = await client!.stampGetWhoami({organizationId: "sub-org-1"});

        expect(stamp.stampHeaderName).toBe("X-Stamp");
        expect(stampOf(stamp.stampHeaderValue)).toMatchObject({
            publicKey: login.sessionKey.publicKey,
            scheme: "SIGNATURE_SCHEME_TK_API_P256",
        });
    });

    it("doesn't use a session opened for another sub-org, and clears it", async () => {
        service.saveCodeLoginSession(codeLogin());

        // The passkey path that follows needs WebAuthn, which Node lacks: it fails here.
        await expect(
            (service as unknown as WithTurnkeyClient)
                .getTurnkeyClient("https://api.turnkey.test", "dimo.org", "parent-org", "sub-org-2"),
        ).rejects.toThrow();
        expect(items.get("signingServiceKey")).toBeUndefined();
        expect(items.get("signingServiceSession")).toBeUndefined();
        expect(items.get("signingServiceWallet")).toBeUndefined();
    });

    it("refuses to save without the app's settings", () => {
        SettingsService.getInstance().privateSettings = undefined;
        expect(() => service.saveCodeLoginSession(codeLogin())).toThrow("Signing service not configured");
        expect(items.size).toBe(0);
    });
});
