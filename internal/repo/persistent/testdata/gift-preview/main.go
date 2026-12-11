// Local synthetic fixture. Fixed loopback database and fake mail/storage only.
package main

import (
	"bytes"
	"context"
	"errors"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	pg "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"log"
	"main/config"
	"main/internal/controller/restapi"
	v1 "main/internal/controller/restapi/v1"
	"main/internal/entity"
	"main/internal/repo/persistent"
	auth "main/internal/usecase/auth"
	presentuc "main/internal/usecase/present"
	useruc "main/internal/usecase/user"
	wishlistuc "main/internal/usecase/wishlist"
	"main/pkg/hasher"
)

type noMail struct{}

func (noMail) Send(context.Context, string, string, string, string) error { return nil }

type noStorage struct{}

func (noStorage) Upload(string, []byte) (string, error) {
	return "", errors.New("synthetic preview: uploads disabled")
}
func (noStorage) Delete(string) error { return nil }
func main() {
	db, e := gorm.Open(pg.Open("host=127.0.0.1 port=55432 user=postgres password=synthetic-local-only dbname=gift_mvp sslmode=disable"), &gorm.Config{})
	if e != nil {
		log.Fatal(e)
	}
	if e = db.AutoMigrate(&persistent.UserModel{}, &persistent.WishlistModel{}, &persistent.PresentModel{}, &persistent.WishlistViewModel{}, &persistent.PresentMetaModel{}); e != nil {
		log.Fatal(e)
	}
	if e = persistent.MigrateAuth(db); e != nil {
		log.Fatal(e)
	}
	if e = persistent.MigrateGifts(db); e != nil {
		log.Fatal(e)
	}
	cfg, _ := config.LoadConfig()
	cfg.App.Env = "development"
	cfg.App.CORSOrigin = "http://localhost:3000,http://localhost:3002"
	cfg.Auth.CookieDomain = ""
	cfg.Auth.AppURL = "http://localhost:3000"
	cfg.Auth.JWTSecret = "synthetic-preview-guest-key"
	service, e := auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: cfg.Auth.AppURL, MailKey: bytes.Repeat([]byte{9}, 32), Mailer: noMail{}})
	if e != nil {
		log.Fatal(e)
	}
	ids := []uuid.UUID{uuid.MustParse("11111111-1111-4111-8111-111111111111"), uuid.MustParse("22222222-2222-4222-8222-222222222222"), uuid.MustParse("33333333-3333-4333-8333-333333333333")}
	hash, _ := bcrypt.GenerateFromPassword([]byte("PreviewGiftAa8"), bcrypt.DefaultCost)
	for i, id := range ids {
		email := []string{"owner", "anya", "boris"}[i] + "@example.org"
		u := persistent.UserModel{ID: id, Username: []string{"preview-owner", "preview-anya", "preview-boris"}[i], DisplayName: []string{"Получатель", "Аня", "Борис"}[i], Password: string(hash)}
		if e = db.Save(&u).Error; e != nil {
			log.Fatal(e)
		}
		a := entity.AuthAccount{UserID: id, Email: &email}
		if e = db.Save(&a).Error; e != nil {
			log.Fatal(e)
		}
	}
	wid := uuid.MustParse("44444444-4444-4444-8444-444444444444")
	pid := uuid.MustParse("55555555-5555-4555-8555-555555555555")
	short := "mvp-gft-one"
	if e = db.FirstOrCreate(&persistent.WishlistModel{ID: wid, Title: "Синтетический вишлист", UserID: ids[0], ShortID: &short, Settings: persistent.SettingsJSON{ShowGiftAvailability: true}}, "id = ?", wid).Error; e != nil {
		log.Fatal(e)
	}
	if e = db.FirstOrCreate(&persistent.PresentModel{ID: pid, WishlistID: wid, Title: "Большой подарок", Type: "single"}, "id = ?", pid).Error; e != nil {
		log.Fatal(e)
	}
	gifts := persistent.NewGiftStore(db, service.QueueGift)
	ctx := context.Background()
	if e = gifts.Configure(ctx, pid, ids[0], true, 250000); e != nil {
		log.Fatal(e)
	}
	// Reset only the synthetic room when restarting this fixture.
	if e = db.Model(&entity.GiftPool{}).Where("present_id = ?", pid).Updates(map[string]interface{}{"organizer": nil, "offered_to": nil, "status": "open", "chat_url": ""}).Error; e != nil {
		log.Fatal(e)
	}
	if e = db.Model(&entity.GiftMember{}).Where("present_id = ?", pid).Update("received", 0).Error; e != nil {
		log.Fatal(e)
	}
	for _, id := range ids[1:] {
		if _, e = gifts.Act(ctx, pid, id, "join", 0, uuid.Nil, ""); e != nil {
			log.Fatal(e)
		}
	}
	if _, e = gifts.Act(ctx, pid, ids[1], "claim", 0, uuid.Nil, ""); e != nil {
		log.Fatal(e)
	}
	if _, e = gifts.Act(ctx, pid, ids[1], "pledge", 100000, uuid.Nil, ""); e != nil {
		log.Fatal(e)
	}
	if _, e = gifts.Act(ctx, pid, ids[2], "pledge", 150000, uuid.Nil, ""); e != nil {
		log.Fatal(e)
	}
	if _, e = gifts.Act(ctx, pid, ids[1], "confirm", 50000, ids[2], ""); e != nil {
		log.Fatal(e)
	}
	users := persistent.NewUserRepo(db)
	wishlists := persistent.NewWishlistRepo(db)
	presents := persistent.NewPresentRepo(db)
	app := fiber.New()
	restapi.NewRouter(app, cfg, useruc.New(users, hasher.New(), cfg.Auth.JWTSecret, ""), wishlistuc.New(wishlists, noStorage{}), presentuc.New(presents, wishlists, noStorage{}, persistent.NewPresentMetaRepo(db)), nil, nil, nil, nil, service)
	v1.NewGiftRouter(app, gifts, service)
	log.Fatal(app.Listen("127.0.0.1:3001"))
}
