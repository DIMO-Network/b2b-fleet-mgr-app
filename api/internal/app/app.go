package app

import (
	"errors"
	"os"
	"strconv"

	"github.com/DIMO-Network/b2b-fleet-mgr-app/internal/config"
	"github.com/DIMO-Network/b2b-fleet-mgr-app/internal/controllers"
	"github.com/DIMO-Network/shared/middleware/metrics"
	jwtware "github.com/gofiber/contrib/jwt"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
	fiberrecover "github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/rs/zerolog"
)

var appCommitHash string

func App(settings *config.Settings, logger *zerolog.Logger, commitHash string) *fiber.App {
	appCommitHash = commitHash
	// all the fiber logic here, routes, authorization
	app := fiber.New(fiber.Config{
		ErrorHandler: func(c *fiber.Ctx, err error) error {
			return ErrorHandler(c, err, logger)
		},
		DisableStartupMessage: true,
		ReadBufferSize:        16000,
		BodyLimit:             5 * 1024 * 1024,
	})
	app.Use(metrics.HTTPMetricsMiddleware)

	app.Use(fiberrecover.New(fiberrecover.Config{
		Next:              nil,
		EnableStackTrace:  true,
		StackTraceHandler: nil,
	}))

	// Reject dot segments, encoded slashes/backslashes and double encoding in
	// the raw path before any route or static handler sees the request.
	app.Use(controllers.RejectUnsafePaths)

	app.Use(cors.New(cors.Config{
		AllowOrigins:     "https://localdev.dimo.org:3008", // localhost development
		AllowMethods:     "GET,POST,PUT,DELETE,OPTIONS,PATCH",
		AllowHeaders:     "Origin, Content-Type, Accept, Authorization, Tenant-Id",
		AllowCredentials: true,
	}))

	// serve static content for production
	app.Get("/", loadStaticIndex)
	// btw we may need routes setup like we do in dimo-admin if we bring in a routing engine etc

	staticConfig := fiber.Static{
		Compress: true,
		MaxAge:   0,
		Index:    "index.html",
	}

	app.Static("/", "./dist", staticConfig)
	app.Static("/assets", "./dist/assets", staticConfig)

	// application routes
	app.Get("/health", healthCheck)
	app.Get("/version", getVersion)

	vehiclesCtrl := controllers.NewVehiclesController(settings, logger)
	identityCtrl := controllers.NewIdentityController(settings, logger)
	settingsCtrl := controllers.NewSettingsController(settings, logger)
	accountsCtrl := controllers.NewAccountsController(settings, logger)
	definitionsCtrl := controllers.NewDefinitionsController(settings, logger)
	genericProxyCtrl := controllers.NewGenericProxyController(settings, logger)

	jwtAuth := jwtware.New(jwtware.Config{
		JWKSetURLs: []string{settings.JwtKeySetURL.String()},
	})
	knownOracles := settings.GetOracles()

	// Public tracking routes (no JWT, validated by share link UUID in backend)
	app.Get("/tracking/:shareID", genericProxyCtrl.TrackingProxy)
	app.Post("/tracking/:shareID/telemetry", genericProxyCtrl.TrackingProxy)
	app.Post("/tracking/:shareID/trips", genericProxyCtrl.TrackingProxy)

	// these are general to the app, not oracle specific
	app.Get("/public/settings", settingsCtrl.GetPublicSettings)
	app.Get("/public/oracles", settingsCtrl.GetOracles)
	app.Get("/identity/vehicle/:tokenID", identityCtrl.GetVehicleByTokenID)
	app.Post("/identity/proxy", identityCtrl.ProxyGraphQLQuery)
	app.Get("/identity/definition/:id", identityCtrl.GetDefinitionByID)
	app.Get("/identity/owner/:owner", identityCtrl.GetOwnerBy0x)
	app.Post("/definitions/decodevin", jwtAuth, definitionsCtrl.DecodeVIN)

	// oracle group with route parameter.
	oracleApp := app.Group("/oracle/:oracleID", jwtAuth, oracleIDMiddleware(knownOracles))
	oracleApp.Get("/permissions", genericProxyCtrl.Proxy)
	// dashboard
	oracleApp.Get("/dashboard/stats", genericProxyCtrl.Proxy)
	// pending vehicles
	oracleApp.Get("/pending-vehicles", genericProxyCtrl.Proxy)
	oracleApp.Post("/pending-vehicles/claim/:imei", genericProxyCtrl.Proxy)
	oracleApp.Post("/pending-vehicle/vin-to-imei/:imei", genericProxyCtrl.Proxy)
	oracleApp.Delete("/pending-vehicle/vin-to-imei/:imei", genericProxyCtrl.Proxy)
	oracleApp.Get("/pending-vehicle-telemetry/:imei", genericProxyCtrl.Proxy)
	oracleApp.Delete("/pending-vehicle-telemetry/:imei", genericProxyCtrl.Proxy)
	oracleApp.Post("/pending-vehicle/command/:imei", vehiclesCtrl.SubmitCommand)

	oracleApp.Get("/vehicles", genericProxyCtrl.Proxy)
	oracleApp.Get("/vehicle/verify", vehiclesCtrl.GetVehiclesVerificationStatus)
	oracleApp.Post("/vehicle/verify", vehiclesCtrl.SubmitVehiclesVerification)
	// fleets
	oracleApp.Get("/fleet/vehicles", genericProxyCtrl.Proxy)
	oracleApp.Get("/fleet/vehicles/apimaz/:vin", genericProxyCtrl.Proxy)
	oracleApp.Post("/fleet/vehicles/apimaz/:vin/sync", genericProxyCtrl.Proxy)
	oracleApp.Post("/fleet/vehicles/r1/sync", genericProxyCtrl.Proxy)
	oracleApp.Patch("/fleet/vehicles/:tokenID/license-plate", genericProxyCtrl.Proxy)
	oracleApp.Get("/fleet/vehicles/:tokenID", genericProxyCtrl.Proxy)
	oracleApp.Get("/fleet/vehicles/telemetry-info/:tokenID", genericProxyCtrl.Proxy)
	oracleApp.Post("/fleet/vehicles/telemetry/:tokenID", genericProxyCtrl.Proxy)
	oracleApp.Post("/fleet/vehicles/fetch", genericProxyCtrl.Proxy)
	oracleApp.Get("/fleet/groups", genericProxyCtrl.Proxy)
	oracleApp.Post("/fleet/groups", genericProxyCtrl.Proxy)
	oracleApp.Get("/fleet/groups/:id", genericProxyCtrl.Proxy)
	oracleApp.Patch("/fleet/groups/:id", genericProxyCtrl.Proxy)
	oracleApp.Delete("/fleet/groups/:id", genericProxyCtrl.Proxy)
	oracleApp.Post("/fleet/vehicles/:tokenID/group/:group_id", genericProxyCtrl.Proxy)
	oracleApp.Delete("/fleet/vehicles/:tokenID/group/:group_id", genericProxyCtrl.Proxy)
	oracleApp.Post("/fleet/vehicles/:imei/inventory", genericProxyCtrl.Proxy)
	oracleApp.Patch("/fleet/vehicles/:tokenID/owner", genericProxyCtrl.Proxy)
	oracleApp.Patch("/fleet/vehicles/:tokenID/sync-from-identity", genericProxyCtrl.Proxy)
	oracleApp.Post("/fleet/vehicles/:tokenID/documents/extract", genericProxyCtrl.Proxy)
	oracleApp.Post("/fleet/vehicles/:tokenID/documents/attest", genericProxyCtrl.Proxy)
	// Vehicle share links
	oracleApp.Get("/fleet/vehicles/shares/:shareID", genericProxyCtrl.Proxy)
	oracleApp.Delete("/fleet/vehicles/shares/:shareID", genericProxyCtrl.Proxy)
	oracleApp.Post("/fleet/vehicles/:tokenID/share", genericProxyCtrl.Proxy)
	oracleApp.Get("/fleet/vehicles/:tokenID/shares", genericProxyCtrl.Proxy)

	// report
	oracleApp.Post("/fleet/reports", genericProxyCtrl.Proxy)
	oracleApp.Get("/fleet/reports/:id", genericProxyCtrl.Proxy)
	oracleApp.Get("/fleet/reports", genericProxyCtrl.Proxy)
	oracleApp.Get("/fleet/report-templates", genericProxyCtrl.Proxy)

	oracleApp.Get("/definitions/top", definitionsCtrl.TopDefinitions)
	oracleApp.Post("/device-definitions/attest", genericProxyCtrl.Proxy)

	// Mint new vehicle
	oracleApp.Get("/vehicle/mint", vehiclesCtrl.GetVehiclesMintData)
	oracleApp.Get("/vehicle/mint/status", vehiclesCtrl.GetVehiclesMintStatus)
	oracleApp.Post("/vehicle/mint", vehiclesCtrl.SubmitVehiclesMintData)

	// Disconnect vehicle
	oracleApp.Get("/vehicle/disconnect", genericProxyCtrl.Proxy)
	oracleApp.Post("/vehicle/disconnect", vehiclesCtrl.SubmitDisconnectData)
	oracleApp.Post("/vehicle/disconnect/shared", vehiclesCtrl.SubmitSharedAccountDisconnect)
	oracleApp.Get("/vehicle/disconnect/status", vehiclesCtrl.GetDisconnectStatus)

	// Transfer vehicle
	oracleApp.Get("/vehicle/transfer", vehiclesCtrl.GetTransferData)
	oracleApp.Post("/vehicle/transfer", vehiclesCtrl.SubmitTransferData)
	oracleApp.Post("/vehicle/transfer/shared", vehiclesCtrl.SubmitSharedAccountTransfer)
	oracleApp.Get("/vehicle/transfer/status", vehiclesCtrl.GetTransferStatus)

	// Delete vehicle
	oracleApp.Get("/vehicle/delete", vehiclesCtrl.GetDeleteData)
	oracleApp.Post("/vehicle/delete", vehiclesCtrl.SubmitDeleteData)
	oracleApp.Post("/vehicle/delete/shared", vehiclesCtrl.SubmitSharedAccountDelete)
	oracleApp.Get("/vehicle/delete/status", vehiclesCtrl.GetDeleteStatus)

	oracleApp.Get("/vehicle/:vin", vehiclesCtrl.GetVehicleFromOracle)
	oracleApp.Post("/vehicle/register", vehiclesCtrl.RegisterVehicle)

	// reset onboarding for deleted vehicles
	oracleApp.Delete("/vehicle/reset-onboarding/:imei", genericProxyCtrl.Proxy)
	oracleApp.Delete("/vehicle/force/:imei", genericProxyCtrl.Proxy)

	// user profiles
	oracleApp.Get("/user-profiles", genericProxyCtrl.Proxy)
	oracleApp.Post("/user-profiles", genericProxyCtrl.Proxy)
	oracleApp.Get("/user-profiles/:wallet", genericProxyCtrl.Proxy)
	oracleApp.Patch("/user-profiles/:wallet", genericProxyCtrl.Proxy)
	oracleApp.Put("/user-profiles/:wallet", genericProxyCtrl.Proxy)

	// accounts
	oracleApp.Get("/account", accountsCtrl.GetAccount)
	oracleApp.Post("/account", accountsCtrl.CreateAccount)
	// Email-code sign-in calls the accounts service from the browser (web/src/services/code-login-service.ts):
	// accounts rate-limits and locks those routes per client IP, which a proxy would collapse into one.
	// account management
	oracleApp.Get("/accounts/admin", genericProxyCtrl.Proxy)
	oracleApp.Get("/accounts/admin/:wallet", genericProxyCtrl.Proxy)
	oracleApp.Put("/accounts/admin", genericProxyCtrl.Proxy)
	oracleApp.Delete("/accounts/admin/:wallet", genericProxyCtrl.Proxy)
	oracleApp.Post("/accounts/admin/grant", genericProxyCtrl.Proxy)
	oracleApp.Get("/account/permissions-available", genericProxyCtrl.Proxy)

	// emails (Kaufmann-only on the oracle side)
	oracleApp.Get("/emails", genericProxyCtrl.Proxy)
	oracleApp.Get("/emails/:messageId/events", genericProxyCtrl.Proxy)

	// settings the app needs to operate, pulled from config / env vars
	oracleApp.Get("/settings", settingsCtrl.GetSettings) // todo some of these are oracle specific

	// Operator console: customer tenants. These reach fleet-tenancy-api through
	// the oracle, which authenticates to it with a developer licence this app
	// does not have. Plain proxies — the oracle checks the user's capability.
	oracleApp.Get("/tenancy/operator", genericProxyCtrl.Proxy)
	oracleApp.Patch("/tenancy/operator", genericProxyCtrl.Proxy)
	oracleApp.Get("/tenancy/customers", genericProxyCtrl.Proxy)
	oracleApp.Post("/tenancy/customers", genericProxyCtrl.Proxy)
	oracleApp.Get("/tenancy/customers/:customerID", genericProxyCtrl.Proxy)
	oracleApp.Patch("/tenancy/customers/:customerID", genericProxyCtrl.Proxy)
	oracleApp.Get("/tenancy/customers/:customerID/members", genericProxyCtrl.Proxy)
	oracleApp.Post("/tenancy/customers/:customerID/members/provision", genericProxyCtrl.Proxy)
	oracleApp.Patch("/tenancy/customers/:customerID/members/:wallet", genericProxyCtrl.Proxy)
	oracleApp.Delete("/tenancy/customers/:customerID/members/:wallet", genericProxyCtrl.Proxy)
	// Invitations on a customer tenant (P3 of the invitations move): invite by
	// email, without creating a wallet on the person's behalf the way
	// provisioning does.
	oracleApp.Get("/tenancy/customers/:customerID/invitations", genericProxyCtrl.Proxy)
	oracleApp.Post("/tenancy/customers/:customerID/invitations", genericProxyCtrl.Proxy)
	oracleApp.Delete("/tenancy/customers/:customerID/invitations/:invitationID", genericProxyCtrl.Proxy)
	oracleApp.Post("/tenancy/customers/:customerID/invitations/:invitationID/resend", genericProxyCtrl.Proxy)
	oracleApp.Get("/tenancy/customers/:customerID/vehicles", genericProxyCtrl.Proxy)
	oracleApp.Post("/tenancy/customers/:customerID/vehicles", genericProxyCtrl.Proxy)
	oracleApp.Delete("/tenancy/customers/:customerID/vehicles/:tokenID", genericProxyCtrl.Proxy)
	// Vehicle memberships — what the customer has paid for, per vehicle, as
	// opposed to the vehicles above, which are what they may see. Registered
	// one by one like everything else here: the proxy has no catch-all, and an
	// unregistered path 404s with proxy_route_not_registered.
	oracleApp.Get("/tenancy/customers/:customerID/memberships", genericProxyCtrl.Proxy)
	oracleApp.Post("/tenancy/customers/:customerID/memberships", genericProxyCtrl.Proxy)
	oracleApp.Post("/tenancy/customers/:customerID/memberships/:membershipID/move", genericProxyCtrl.Proxy)
	oracleApp.Post("/tenancy/customers/:customerID/memberships/:membershipID/renew", genericProxyCtrl.Proxy)
	oracleApp.Delete("/tenancy/customers/:customerID/memberships/:membershipID", genericProxyCtrl.Proxy)

	oracleApp.Get("/tenants", genericProxyCtrl.Proxy)
	oracleApp.Post("/tenant", genericProxyCtrl.Proxy)
	oracleApp.Get("/tenant/settings", genericProxyCtrl.Proxy)
	oracleApp.Post("/tenant/settings", genericProxyCtrl.Proxy)
	oracleApp.Post("/tenant/sync-kore", genericProxyCtrl.Proxy)
	// The AA fleet wallet (fleet-tenancy-api plan 08): the oracle proxies these
	// on to the tenancy service, which owns the credential. The PUT body holds
	// the wallet's root private key for the length of one forward — nothing here
	// stores or logs it.
	oracleApp.Get("/tenant/aa-wallet", genericProxyCtrl.Proxy)
	oracleApp.Put("/tenant/aa-wallet", genericProxyCtrl.Proxy)
	oracleApp.Delete("/tenant/aa-wallet", genericProxyCtrl.Proxy)

	// Fall-through 404 for the oracle group. Distinguishes "this b2b proxy doesn't know
	// about that path" from "the upstream oracle returned 404". Upstream-passthrough 404s
	// carry the X-Proxied-By header set by ProxyRequest and the upstream's own JSON body;
	// this handler emits a stable code clients can switch on.
	oracleApp.Use(func(c *fiber.Ctx) error {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error":  "Proxy route not registered in b2b api",
			"code":   "proxy_route_not_registered",
			"method": c.Method(),
			"path":   c.Path(),
		})
	})

	return app
}

func healthCheck(c *fiber.Ctx) error {
	res := map[string]interface{}{
		"data": "Server is up and running",
	}

	err := c.JSON(res)

	if err != nil {
		return err
	}

	return nil
}

func getVersion(c *fiber.Ctx) error {
	return c.JSON(fiber.Map{
		"commit": appCommitHash,
	})
}

func loadStaticIndex(ctx *fiber.Ctx) error {
	dat, err := os.ReadFile("dist/index.html")
	if err != nil {
		return err
	}
	ctx.Set("Content-Type", "text/html; charset=utf-8")
	return ctx.Status(fiber.StatusOK).Send(dat)
}

// ErrorHandler custom handler to log recovered errors using our logger and return json instead of string
func ErrorHandler(c *fiber.Ctx, err error, logger *zerolog.Logger) error {
	code := fiber.StatusInternalServerError // Default 500 statuscode

	var e *fiber.Error
	isFiberErr := errors.As(err, &e)
	if isFiberErr {
		// Override status code if fiber.Error type
		code = e.Code
	}
	c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	codeStr := strconv.Itoa(code)

	if code != fiber.StatusNotFound {
		logger.Err(err).Str("httpStatusCode", codeStr).
			Str("httpMethod", c.Method()).
			Str("httpPath", c.Path()).
			Msg("caught an error from http request")
	}
	// return an opaque error if we're in a higher level environment and we haven't specified an fiber type err.
	//if !isFiberErr && isProduction {
	//	err = fiber.NewError(fiber.StatusInternalServerError, "Internal error")
	//}

	return c.Status(code).JSON(ErrorRes{
		Code:    code,
		Message: err.Error(),
	})
}

type ErrorRes struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Create a middleware to capture the oracleID parameter
func oracleIDMiddleware(oracles []config.Oracle) fiber.Handler {
	return func(c *fiber.Ctx) error {
		// Get the oracleID from the params
		oracleID := c.Params("oracleID")
		found := false
		for _, oracle := range oracles {
			if oracle.OracleID == oracleID {
				found = true
				break
			}
		}
		if !found {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"error": "Invalid oracleID" + oracleID,
			})
		}
		// Store it in the locals for use in subsequent handlers
		c.Locals("oracleID", oracleID)

		// Continue to the next middleware/handler
		return c.Next()
	}
}
