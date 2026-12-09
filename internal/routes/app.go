package routes

import (
	"errors"
	"log"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/recover"
)

// NewApp returns a Fiber app that survives handler panics and always reports
// errors as {"error": "..."}, the shape the mobile app reads.
func NewApp() *fiber.App {
	app := fiber.New(fiber.Config{
		AppName:      "Bingoals API",
		ErrorHandler: jsonErrorHandler,
	})
	app.Use(recover.New(recover.Config{EnableStackTrace: true}))
	return app
}

func jsonErrorHandler(c *fiber.Ctx, err error) error {
	var fiberErr *fiber.Error
	if errors.As(err, &fiberErr) {
		return c.Status(fiberErr.Code).JSON(fiber.Map{"error": fiberErr.Message})
	}
	log.Printf("unhandled error on %s %s: %v", c.Method(), c.Path(), err)
	return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Something went wrong"})
}
