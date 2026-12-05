import {decryptCredentialBundle, getPublicKey} from "@turnkey/crypto";
import {uint8ArrayFromHexString, uint8ArrayToHexString} from "@turnkey/encoding";

/**
 * What a stored signing session's token is:
 * - "session_key": an email-code session from accounts v2 (/api/v2/login/email). The stored
 *   key is the session's own key, already an API key on the account's Turnkey user, and the
 *   token is Turnkey's session JWT.
 * - absent: a passkey session. The token is a credential bundle encrypted to the stored key.
 */
export type StoredSessionKind = "session_key";

/** The API key pair that stamps Turnkey requests for a stored session. */
export function sessionApiKey(
    session: {token: string; kind?: StoredSessionKind},
    storedKey: string,
): {apiPublicKey: string; apiPrivateKey: string} {
    const apiPrivateKey = session.kind === "session_key"
        ? storedKey
        : decryptCredentialBundle(session.token, storedKey);
    const apiPublicKey = uint8ArrayToHexString(
        getPublicKey(uint8ArrayFromHexString(apiPrivateKey), true),
    );
    return {apiPublicKey, apiPrivateKey};
}
