package v1

import (
	"errors"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"main/internal/entity"

	"main/internal/controller/restapi/v1/response"
	"main/internal/usecase"
)

func getUserID(c *fiber.Ctx) (uuid.UUID, error) {
	user, ok := c.Locals("authUser").(entity.User)
	if !ok || user.ID == uuid.Nil {
		return uuid.Nil, errors.New("требуется вход")
	}
	return user.ID, nil
}
func stringToBool(s string) bool {
	return s == "true" || s == "1"
}

// ownerError переводит отказ по правам в 403, всё остальное — в переданный
// статус. Без отдельной ветки чужой вишлист отвечал бы «500 internal error»,
// хотя запрос отработал ровно так, как должен.
func ownerError(c *fiber.Ctx, err error, fallback int) error {
	if errors.Is(err, usecase.ErrForbidden) {
		return c.Status(fiber.StatusForbidden).JSON(response.Error(err.Error()))
	}
	return c.Status(fallback).JSON(response.Error(err.Error()))
}

func getOptionalUserID(c *fiber.Ctx) *uuid.UUID {
	id, err := getUserID(c)
	if err != nil {
		return nil
	}
	return &id
}
