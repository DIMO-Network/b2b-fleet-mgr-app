import { LitElement, html, nothing } from 'lit';
import {msg, str} from '@lit/localize';
import {customElement, property, state} from "lit/decorators.js";
import {SigningService} from "@services/signing-service.ts";
import {SettingsService} from "@services/settings-service.ts";
import {CodeLoginError, CodeLoginService, toCodeLoginError} from "@services/code-login-service.ts";

// Email-code sign-in on the accounts service's v2 routes (see code-login-service.ts). The
// browser calls accounts directly: its limits are per client IP.
@customElement('otp-modal-element')
export class OtpModalElement extends LitElement {

    @property({ attribute: true, type: Boolean })
    public open: boolean = false;

    @property({ attribute: true, type: String })
    public email: string = '';

    // The code accounts last sent for this modal, and Turnkey's target to seal it to.
    private codeId: string;
    private encryptionTarget: string;

    private signService: SigningService;
    private settings: SettingsService;

    @state() private otpValues: string[] = Array(6).fill('');

    @state() private errorText: string = '';

    // A request is in flight: the buttons wait for it.
    @state() private busy: boolean = false;

    // After a 429, both buttons stay off until Retry-After has passed (ms since the epoch).
    @state() private retryAt: number = 0;
    private retryTimer?: ReturnType<typeof setTimeout>;

    constructor() {
        super();
        this.signService = SigningService.getInstance();
        this.settings = SettingsService.getInstance();
        this.codeId = '';
        this.encryptionTarget = '';
    }

    createRenderRoot() {
        return this;
    }

    connectedCallback() {
        super.connectedCallback();
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        clearTimeout(this.retryTimer);
    }

    private get waiting(): boolean {
        return this.retryAt > Date.now();
    }

    private codeLogin(): CodeLoginService {
        const accountsApiUrl = this.settings.privateSettings?.accountsApiUrl;
        if (!accountsApiUrl) {
            throw new CodeLoginError("unavailable", "the accounts API URL is not configured");
        }
        return new CodeLoginService(accountsApiUrl);
    }

    public async requestOtp()  {
        if (this.busy || this.waiting) return;
        this.busy = true;
        this.errorText = '';

        try {
            const {codeId, encryptionTarget} = await this.codeLogin().sendCode(this.email);
            this.codeId = codeId;
            this.encryptionTarget = encryptionTarget;
        } catch (error) {
            this.showError(toCodeLoginError(error));
        } finally {
            this.busy = false;
        }
    }

    private handleInput(e: InputEvent, index: number) {
        const input = e.target as HTMLInputElement;
        const value = input.value.replace(/\D/, '');

        this.otpValues = [
            ...this.otpValues.slice(0, index),
            value,
            ...this.otpValues.slice(index + 1),
        ];

        if (value && index < this.otpValues.length - 1) {
            this.updateComplete.then(() => {
                const next = this.querySelectorAll<HTMLInputElement>('input')[index + 1];
                next?.focus();
            });
        }
    }


    private handleKeyDown(e: KeyboardEvent, index: number) {
        if (e.key === 'Backspace' && !this.otpValues[index] && index > 0) {
            const prev = this.querySelectorAll<HTMLInputElement>('input')[index - 1];
            prev?.focus();
        }
    }

    private handlePaste(e: ClipboardEvent) {
        e.preventDefault();

        const pasted = e.clipboardData?.getData('text') ?? '';
        const digits = pasted.replace(/\D/g, '').slice(0, this.otpValues.length);

        // Fill values
        digits.split('').forEach((d, i) => {
            this.otpValues[i] = d;
        });

        this.requestUpdate();

        // Focus next empty or last input
        const inputs = this.shadowRoot?.querySelectorAll<HTMLInputElement>('input');
        const nextIndex = Math.min(digits.length, this.otpValues.length - 1);
        inputs?.[nextIndex]?.focus();
    }

    private async confirmOtp() {
        if (this.busy || this.waiting) return;
        if (!this.codeId) {
            this.errorText = msg('No code has been sent yet. Select Resend to get one.');
            return;
        }

        this.busy = true;
        this.errorText = '';
        try {
            const login = await this.codeLogin().logIn({
                email: this.email,
                codeId: this.codeId,
                encryptionTarget: this.encryptionTarget,
                code: this.otpValues.join(''),
            });
            this.signService.saveCodeLoginSession(login);
        } catch (error) {
            this.showError(toCodeLoginError(error));
            return;
        } finally {
            this.busy = false;
        }

        this.dispatchEvent(new CustomEvent('otp-completed', {  }));
        this.otpValues = Array(6).fill('');
        if (this.open) this.open = false;
    }

    private showError(error: CodeLoginError) {
        // eslint-disable-next-line no-console
        console.warn(`Code sign-in failed (${error.kind}):`, error.message);

        switch (error.kind) {
            case "invalid_code":
                this.errorText = msg('That code is wrong or has expired. Enter it again, or select Resend for a new code.');
                this.otpValues = Array(6).fill('');
                this.updateComplete.then(() => this.querySelector<HTMLInputElement>('.otp-inputs input')?.focus());
                break;
            case "no_account":
                this.errorText = msg('There is no DIMO account for this email.');
                break;
            case "rate_limited":
                this.errorText = this.rateLimitedText(error.retryAfterSeconds);
                break;
            case "needs_support":
                this.errorText = msg('This email can’t sign in with a code. Please contact DIMO support.');
                break;
            default:
                this.errorText = msg('Sign-in is not available right now. Please try again.');
        }
    }

    private rateLimitedText(retryAfterSeconds?: number): string {
        if (!retryAfterSeconds || retryAfterSeconds <= 0) {
            return msg('Too many attempts. Wait a few minutes, then try again.');
        }

        clearTimeout(this.retryTimer);
        this.retryAt = Date.now() + retryAfterSeconds * 1000;
        this.retryTimer = setTimeout(() => {
            this.retryAt = 0;
        }, retryAfterSeconds * 1000);

        if (retryAfterSeconds < 60) {
            return msg(str`Too many attempts. Try again in ${retryAfterSeconds} seconds.`);
        }
        if (retryAfterSeconds < 90 * 60) {
            const minutes = Math.ceil(retryAfterSeconds / 60);
            return msg(str`Too many attempts. Try again in ${minutes} minutes.`);
        }
        const hours = Math.ceil(retryAfterSeconds / 3600);
        return msg(str`Too many attempts. Try again in ${hours} hours.`);
    }

    render() {
        if (!this.open){
            return nothing;
        }
        const disabled = this.busy || this.waiting;
        return html`
            <div class="modal-overlay">
                <div class="modal-content">
                    <div class="modal-header">
                        <h3>${msg('Enter OTP')}</h3>
                        <button type="button" class="modal-close" @click=${this.closeModal}>×</button>
                    </div>                    
                    <div class="modal-body">
                        <div class="message">
                            ${msg('Please enter the 6 digit code sent to your email.')}
                        </div>
                        <div class="otp-inputs">
                            ${this.otpValues.map(
                                    (v, i) => html`
                                <input
                                  .value=${v}
                                  maxlength="1"
                                  inputmode="numeric"
                                  @input=${(e: InputEvent) => this.handleInput(e, i)}
                                  @keydown=${(e: KeyboardEvent) => this.handleKeyDown(e, i)}
                                  @paste=${(e: ClipboardEvent) => this.handlePaste(e)}                                  
                                />
                              `
                            )}
                        </div>                        
                        ${this.errorText ? html`
                            <div class="alert alert-error" role="alert">${this.errorText}</div>
                        ` : nothing}
                    </div>
                    <div class="modal-footer">
                        <button @click=${this.requestOtp} ?disabled=${disabled}>${msg('Resend')}</button>
                        <button @click=${this.confirmOtp} ?disabled=${disabled}>${msg('Confirm')}</button>
                    </div>
                </div>
            </div>
        `;
    }

    private closeModal() {
        clearTimeout(this.retryTimer);
        this.open = false;
        this.codeId = '';
        this.encryptionTarget = '';
        this.email = '';
        this.otpValues = Array(6).fill('');
        this.errorText = '';

        // Dispatch event to parent
        this.dispatchEvent(new CustomEvent('otp-closed', { }));
    }

}
