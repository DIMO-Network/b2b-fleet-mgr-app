import {ApiService} from "@services/api-service.ts";

export interface PublicSettings {
    "clientId": `0x${string}`,
    "loginUrl": string
}

export interface PrivateSettings {
    accountsApiUrl: string,
    paymasterUrl: string,
    rpcUrl: string,
    bundlerUrl: string,
    environment: "prod" | "dev",
    turnkeyOrgId: string,
    turnkeyApiUrl: string,
    turnkeyRpId: string,
}

export interface AccountInfo {
    subOrganizationId: string,
    isDeployed: boolean,
    hasPasskey: boolean,
    emailVerified: boolean,
    authenticators: any[] // do we need more details here?
}

export interface SharingInfo {
    enabled: boolean,
    grantee?: string,
    permissions?: Record<number, boolean>,
    ownerEnabled?: boolean,
    ownerAddress?: string,
    ownerEmailAddress?: string
}

export interface TenantSettings {
    id: string;
    name: string;
    kore_client_id: string;
    has_kore_secret: boolean;
    command_password: string;
    dimo_client_id: string;
    has_dimo_secret: boolean;
    signer_address?: string;
}

const PRIVATE_SETTINGS_KEY = "appPrivateSettings";
const PUBLIC_SETTINGS_KEY = "appPublicSettings";
const ACCOUNT_INFO_KEY = "accountInfo";
const SHARING_INFO_KEY = "sharingInfo";
const TENANT_SETTINGS_KEY = "tenantSettings";

export class SettingsService {
    static instance = new SettingsService();

    // TODO: Make those private later
    publicSettings?: PublicSettings;
    privateSettings?: PrivateSettings;
    accountInfo?: AccountInfo;
    sharingInfo?: SharingInfo;
    tenantSettings?: TenantSettings;
    // Tenant/oracle state is now managed by OracleTenantService

    private apiService = ApiService.getInstance();

    static getInstance() {
        return SettingsService.instance;
    }

    constructor() {
        this.publicSettings = this.loadPublicSettings();
        this.privateSettings = this.loadPrivateSettings();
        this.accountInfo = this.loadAccountInfo();
        this.sharingInfo = this.loadSharingInfo();
        this.tenantSettings = this.loadTenantSettings();
    }

    async fetchPrivateSettings() {
        const response = await this.apiService.callApi<PrivateSettings>("GET", "/settings", null, true);

        if (response.success) {
            this.privateSettings = response.data!;
            this.savePrivateSettings();
            return this.privateSettings;
        }

        return null;
    }

    async fetchPublicSettings() {
        const response = await this.apiService.callApi<PublicSettings>("GET", "/public/settings", null, true, false);

        if (response.success) {
            this.publicSettings = response.data!;
            this.savePublicSettings();
            return this.publicSettings;
        }

        return null;
    }

    async fetchAccountInfo(params: { email?: string; walletAddress?: string }) {
        const apiUrl = this.privateSettings?.accountsApiUrl;
        if (!apiUrl) return null;

        const query = new URLSearchParams();

        if (params.email) {
            query.set("email", params.email);
        }

        if (params.walletAddress) {
            query.set("walletAddress", params.walletAddress);
        }

        // accounts v2's server lookup: without a token it answers v1's basic body.
        const url = `${apiUrl}/api/v2/server/accounts?${query.toString()}`;

        const response = await this.apiService.callApi<AccountInfo>(
            "GET",
            url,
            null,
            false,
            true,
            false
        );

        if (response.success) {
            this.accountInfo = response.data!;
            this.saveAccountInfo();
            return this.accountInfo;
        }

        return null;
    }

    async fetchTenantSettings() {
        const response = await this.apiService.callApi<TenantSettings>("GET", "/tenant/settings", null, true, true, true);

        if (response.success) {
            this.tenantSettings = response.data!;
            this.saveTenantSettings();
            return this.tenantSettings;
        }

        return null;
    }

    savePublicSettings() {
        localStorage.setItem(PUBLIC_SETTINGS_KEY, JSON.stringify(this.publicSettings));
    }

    savePrivateSettings() {
        localStorage.setItem(PRIVATE_SETTINGS_KEY, JSON.stringify(this.privateSettings));
    }

    saveAccountInfo() {
        localStorage.setItem(ACCOUNT_INFO_KEY, JSON.stringify(this.accountInfo));
    }

    saveSharingInfo() {
        localStorage.setItem(SHARING_INFO_KEY, JSON.stringify(this.sharingInfo));
    }

    saveTenantSettings() {
        localStorage.setItem(TENANT_SETTINGS_KEY, JSON.stringify(this.tenantSettings));
    }

    loadFromLocalStorage(key: string) {
        const ls = localStorage.getItem(key);
        return ls ? JSON.parse(ls) : undefined;
    }

    loadPublicSettings(): PublicSettings | undefined {
        return this.loadFromLocalStorage(PUBLIC_SETTINGS_KEY);
    }

    loadPrivateSettings(): PrivateSettings | undefined {
        return this.loadFromLocalStorage(PRIVATE_SETTINGS_KEY);
    }

    loadAccountInfo(): AccountInfo | undefined {
        return this.loadFromLocalStorage(ACCOUNT_INFO_KEY);
    }

    loadSharingInfo(): SharingInfo | undefined {
        return this.loadFromLocalStorage(SHARING_INFO_KEY);
    }

    loadTenantSettings(): TenantSettings | undefined {
        return this.loadFromLocalStorage(TENANT_SETTINGS_KEY);
    }
}