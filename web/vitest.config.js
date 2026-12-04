import { defineConfig } from 'vitest/config';
import tsconfigPaths from 'vite-tsconfig-paths';

// Unit tests only: none of vite.config.js's dev-server and build plugins.
export default defineConfig({
    plugins: [tsconfigPaths()],
    resolve: {
        // @dimo-network/transactions seals the email code with its own nested copy of
        // @turnkey/crypto. Real encryption targets are signed by Turnkey's enclave, so the
        // login tests stub that one call; resolving every import to one copy lets vi.mock
        // reach the SDK's import as well.
        dedupe: ['@turnkey/crypto'],
    },
    test: {
        include: ['src/**/*.test.ts'],
        environment: 'node',
        server: {
            deps: {
                // Run through vite rather than loaded by Node directly, so its imports see the mocks.
                inline: [/node_modules\/@dimo-network\/transactions\/dist\//],
            },
        },
    },
});
