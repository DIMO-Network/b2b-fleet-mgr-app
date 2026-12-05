import {describe, expect, it, vi} from "vitest";

const decrypt = vi.hoisted(() => vi.fn());
vi.mock("@turnkey/crypto", async (importOriginal) => ({
    ...(await importOriginal<typeof import("@turnkey/crypto")>()),
    decryptCredentialBundle: decrypt,
}));

import {generateP256KeyPair} from "@turnkey/crypto";
import {sessionApiKey} from "./session-api-key.ts";

describe("sessionApiKey", () => {
    it("stamps an email-code session with its own session key", () => {
        const sessionKey = generateP256KeyPair();

        expect(sessionApiKey({token: "session-jwt", kind: "session_key"}, sessionKey.privateKey)).toEqual({
            apiPrivateKey: sessionKey.privateKey,
            apiPublicKey: sessionKey.publicKey,
        });
        expect(decrypt).not.toHaveBeenCalled();
    });

    it("still decrypts a passkey session's credential bundle with the stored key", () => {
        const targetKey = generateP256KeyPair();
        const apiKey = generateP256KeyPair();
        decrypt.mockReturnValueOnce(apiKey.privateKey);

        expect(sessionApiKey({token: "credential-bundle"}, targetKey.privateKey)).toEqual({
            apiPrivateKey: apiKey.privateKey,
            apiPublicKey: apiKey.publicKey,
        });
        expect(decrypt).toHaveBeenCalledWith("credential-bundle", targetKey.privateKey);
    });
});
