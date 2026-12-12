package present

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"main/internal/entity"
	"main/internal/repo"
	"main/internal/usecase"
	"main/pkg/imagefile"
	minioPkg "main/pkg/minio"
)

type presentUseCase struct {
	presentRepo  repo.PresentRepo
	wishlistRepo repo.WishlistRepo
	fileStorage  minioPkg.FileStorage
	metaRepo     repo.PresentMetaRepo
}

func New(presentRepo repo.PresentRepo, wishlistRepo repo.WishlistRepo, fileStorage minioPkg.FileStorage, metaRepo repo.PresentMetaRepo) usecase.PresentUseCase {
	return &presentUseCase{
		presentRepo:  presentRepo,
		wishlistRepo: wishlistRepo,
		fileStorage:  fileStorage,
		metaRepo:     metaRepo,
	}
}

// assertOwner — подарки правит только владелец вишлиста.
//
// JWT подтверждает, кто пришёл, но не чей вишлист он открыл: без этой проверки
// любой залогиненный человек добавлял бы и удалял подарки в чужих списках,
// зная только UUID из публичной ссылки.
func (uc *presentUseCase) assertOwner(ctx context.Context, userID, wishlistID uuid.UUID) error {
	w, err := uc.wishlistRepo.GetByID(ctx, wishlistID)
	if err != nil {
		return errors.New("вишлист с таким ID не существует")
	}
	if w.UserID != userID {
		return usecase.ErrForbidden
	}
	return nil
}

func (uc *presentUseCase) Create(ctx context.Context, userID, wishlistID uuid.UUID, input usecase.CreatePresentInput) (entity.Present, error) {
	if err := uc.assertOwner(ctx, userID, wishlistID); err != nil {
		return entity.Present{}, err
	}
	if input.PoolTarget != nil && (*input.PoolTarget <= 0 || *input.PoolTarget > entity.MaxGiftAmount) {
		return entity.Present{}, errors.New("укажите цель складчины от 0,01 до 100 000 000 ₽")
	}

	if err := validateDescription(input.Description); err != nil {
		return entity.Present{}, err
	}

	links, err := normalizeLinks(input.Links)
	if err != nil {
		return entity.Present{}, err
	}

	count, err := uc.presentRepo.CountByWishlistID(ctx, wishlistID)
	if err != nil {
		return entity.Present{}, fmt.Errorf("count presents: %w", err)
	}
	if count >= usecase.MaxPresentsPerWishlist {
		return entity.Present{}, errors.New("достигнут лимит подарков (100)")
	}
	if err := validatePresentFields(input.Title, input.Description, input.Link, input.CoverURL); err != nil {
		return entity.Present{}, err
	}

	coverURL, err := uc.resolveCover(input.CoverData, input.CoverName, input.CoverURL)
	if err != nil {
		return entity.Present{}, err
	}

	price, err := parsePrice(input.PriceStr)
	if err != nil {
		return entity.Present{}, err
	}

	p := entity.Present{
		ID:          uuid.New(),
		WishlistID:  wishlistID,
		Title:       input.Title,
		Description: input.Description,
		Cover:       coverURL,
		Links:       links,
		Price:       price,
		Reserved:    false,
		Type:        normalizeType(input.Type),
		Images:      input.Images,
		Link:        input.Link,
		IsMain:      input.IsMain,
		// Новый подарок встаёт в конец: порядок, выставленный руками, не
		// должен перемешиваться от каждого добавления.
		SortOrder: int(count),
	}

	if input.PoolTarget != nil {
		p.PoolConfigured = true
		err = uc.presentRepo.CreateWithPool(ctx, p, *input.PoolTarget)
	} else {
		err = uc.presentRepo.Create(ctx, p)
	}
	if err != nil {
		return entity.Present{}, fmt.Errorf("create present: %w", err)
	}
	if p.IsMain {
		if err := uc.presentRepo.ClearMain(ctx, wishlistID, p.ID); err != nil {
			return entity.Present{}, fmt.Errorf("clear main: %w", err)
		}
	}

	if err := uc.wishlistRepo.IncrementPresentsCount(ctx, wishlistID); err != nil {
		return entity.Present{}, fmt.Errorf("increment presents count: %w", err)
	}

	if input.Source != "" {
		meta := entity.PresentMeta{
			PresentID:   p.ID,
			Source:      input.Source,
			OriginalURL: input.OriginalURL,
			Category:    input.Category,
			Brand:       input.Brand,
			ParsedAt:    time.Now().UTC(),
		}
		if err := uc.metaRepo.Upsert(ctx, meta); err != nil {
			log.Printf("present_meta upsert failed for present %s: %v", p.ID, err)
		}
	}

	return p, nil
}

func (uc *presentUseCase) GetByID(ctx context.Context, userID, id uuid.UUID) (entity.Present, error) {
	p, err := uc.presentRepo.GetByID(ctx, id)
	if err != nil {
		return entity.Present{}, err
	}
	if err := uc.assertOwner(ctx, userID, p.WishlistID); err != nil {
		return entity.Present{}, err
	}
	return p, nil
}

func (uc *presentUseCase) GetReservationNames(ctx context.Context, userID, wishlistID uuid.UUID) (map[uuid.UUID]string, error) {
	if err := uc.assertOwner(ctx, userID, wishlistID); err != nil {
		return nil, err
	}
	presents, err := uc.presentRepo.GetAllByWishlistID(ctx, wishlistID)
	if err != nil {
		return nil, fmt.Errorf("get reservations: %w", err)
	}
	names := make(map[uuid.UUID]string)
	for _, present := range presents {
		if present.Reserved {
			names[present.ID] = present.ReservedByName
		}
	}
	return names, nil
}

func (uc *presentUseCase) GetAllByWishlist(ctx context.Context, wishlistID, viewerID uuid.UUID) ([]entity.Present, error) {
	presents, err := uc.presentRepo.GetAllByWishlistID(ctx, wishlistID)
	if err != nil {
		return nil, err
	}
	// Настройка скрывает имена от всех гостей. Владелец открывает их
	// только отдельным явным запросом GetReservationNames.
	w, err := uc.wishlistRepo.GetByID(ctx, wishlistID)
	if err != nil {
		return nil, fmt.Errorf("wishlist not found: %w", err)
	}
	if w.UserID != viewerID && !guestPresentsVisible(w) {
		return nil, usecase.ErrForbidden
	}
	if !w.Settings.ShowGiftAvailability || w.UserID == viewerID {
		for i := range presents {
			presents[i].ReservedByName = ""
		}
	}
	return presents, nil
}

func (uc *presentUseCase) Update(ctx context.Context, userID, id uuid.UUID, input usecase.CreatePresentInput) (entity.Present, error) {
	if input.PoolTarget != nil {
		return entity.Present{}, errors.New("измените цель в настройках складчины")
	}
	if err := validatePresentFields(input.Title, input.Description, input.Link, input.CoverURL); err != nil {
		return entity.Present{}, err
	}

	p, err := uc.presentRepo.GetByID(ctx, id)
	if err != nil {
		return entity.Present{}, fmt.Errorf("present not found: %w", err)
	}

	if err := uc.assertOwner(ctx, userID, p.WishlistID); err != nil {
		return entity.Present{}, err
	}

	if err := validateDescription(input.Description); err != nil {
		return entity.Present{}, err
	}

	links, err := normalizeLinks(input.Links)
	if err != nil {
		return entity.Present{}, err
	}

	p.Title = input.Title
	p.Description = input.Description
	p.Links = links
	p.Link = input.Link
	p.Type = normalizeType(input.Type)
	p.Images = input.Images
	p.IsMain = input.IsMain

	price, err := parsePrice(input.PriceStr)
	if err != nil {
		return entity.Present{}, err
	}
	p.Price = price

	coverURL, err := uc.resolveCover(input.CoverData, input.CoverName, input.CoverURL)
	if err != nil {
		return entity.Present{}, err
	}
	p.Cover = coverURL

	if p.IsMain {
		if err := uc.presentRepo.ClearMain(ctx, p.WishlistID, p.ID); err != nil {
			return entity.Present{}, fmt.Errorf("clear main: %w", err)
		}
	}
	if err := uc.presentRepo.Update(ctx, p); err != nil {
		return entity.Present{}, fmt.Errorf("update present: %w", err)
	}

	if input.Source != "" {
		meta := entity.PresentMeta{
			PresentID:   p.ID,
			Source:      input.Source,
			OriginalURL: input.OriginalURL,
			Category:    input.Category,
			Brand:       input.Brand,
			ParsedAt:    time.Now().UTC(),
		}
		if err := uc.metaRepo.Upsert(ctx, meta); err != nil {
			log.Printf("present_meta upsert failed for present %s: %v", p.ID, err)
		}
	}

	return p, nil
}

func (uc *presentUseCase) Delete(ctx context.Context, userID, wishlistID, id uuid.UUID) error {
	if err := uc.assertOwner(ctx, userID, wishlistID); err != nil {
		return err
	}
	p, err := uc.presentRepo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if p.WishlistID != wishlistID {
		return usecase.ErrForbidden
	}
	if err := uc.presentRepo.Delete(ctx, id); err != nil {
		return fmt.Errorf("delete present: %w", err)
	}
	if err := uc.wishlistRepo.DecrementPresentsCount(ctx, wishlistID); err != nil {
		return fmt.Errorf("decrement presents count: %w", err)
	}
	return nil
}

func (uc *presentUseCase) Reserve(ctx context.Context, id, guestID uuid.UUID, name string) error {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > entity.MaxReserverNameLen {
		return fmt.Errorf("подпись длиннее %d символов", entity.MaxReserverNameLen)
	}

	if err := uc.assertGuestPresents(ctx, id); err != nil {
		return err
	}
	reserved, err := uc.presentRepo.Reserve(ctx, id, guestID, name)
	if err != nil {
		return fmt.Errorf("reserve present: %w", err)
	}
	if reserved {
		return nil
	}

	// Условный апдейт не различает «нет такого подарка» и «уже заняли»,
	// поэтому причину выясняем отдельным чтением — только когда не повезло.
	if _, err := uc.presentRepo.GetByID(ctx, id); err != nil {
		return fmt.Errorf("present not found: %w", err)
	}
	return errors.New("упс... подарок уже был забронирован, пожалуйста перезагрузите страницу")
}

func (uc *presentUseCase) Release(ctx context.Context, id, guestID uuid.UUID) error {
	released, err := uc.presentRepo.Release(ctx, id, guestID)
	if err != nil {
		return fmt.Errorf("release present: %w", err)
	}
	if released {
		return nil
	}

	if _, err := uc.presentRepo.GetByID(ctx, id); err != nil {
		return fmt.Errorf("present not found: %w", err)
	}
	return errors.New("снять бронь может только тот, кто её поставил")
}

func (uc *presentUseCase) Reorder(ctx context.Context, userID, wishlistID uuid.UUID, ids []uuid.UUID) error {
	if err := uc.assertOwner(ctx, userID, wishlistID); err != nil {
		return err
	}
	if len(ids) > usecase.MaxPresentsPerWishlist {
		return errors.New("слишком много подарков в запросе")
	}
	if err := uc.presentRepo.Reorder(ctx, wishlistID, ids); err != nil {
		return fmt.Errorf("reorder presents: %w", err)
	}
	return nil
}

func (uc *presentUseCase) SetGifted(ctx context.Context, userID, id uuid.UUID, gifted bool) (entity.Present, error) {
	p, err := uc.presentRepo.GetByID(ctx, id)
	if err != nil {
		return entity.Present{}, fmt.Errorf("present not found: %w", err)
	}
	if err := uc.assertOwner(ctx, userID, p.WishlistID); err != nil {
		return entity.Present{}, err
	}
	if err := uc.presentRepo.SetGifted(ctx, id, gifted); err != nil {
		return entity.Present{}, fmt.Errorf("set gifted: %w", err)
	}
	p.Gifted = gifted
	return p, nil
}

func (uc *presentUseCase) Join(ctx context.Context, id, guestID uuid.UUID) error {
	if guestID == uuid.Nil {
		return usecase.ErrForbidden
	}
	if err := uc.assertGuestPresents(ctx, id); err != nil {
		return err
	}
	return uc.presentRepo.SetGroupParticipation(ctx, id, guestID, true)
}
func (uc *presentUseCase) Leave(ctx context.Context, id, guestID uuid.UUID) error {
	if guestID == uuid.Nil {
		return usecase.ErrForbidden
	}
	return uc.presentRepo.SetGroupParticipation(ctx, id, guestID, false)
}

func (uc *presentUseCase) resolveCover(data []byte, name, coverURL string) (string, error) {
	if len(data) > 0 {
		if err := imagefile.Validate(data); err != nil {
			return "", err
		}
		uploaded, err := uc.fileStorage.Upload(name, data)
		if err != nil {
			return "", fmt.Errorf("upload cover: %w", err)
		}
		return uploaded, nil
	}
	return coverURL, nil
}

func validatePresentFields(title, description, link, coverURL string) error {
	if len([]rune(title)) > usecase.MaxTitleLen {
		return fmt.Errorf("title exceeds maximum length of %d characters", usecase.MaxTitleLen)
	}
	if len([]rune(description)) > usecase.MaxDescriptionLen {
		return fmt.Errorf("description exceeds maximum length of %d characters", usecase.MaxDescriptionLen)
	}
	if len(link) > usecase.MaxURLLen {
		return fmt.Errorf("link exceeds maximum URL length of %d", usecase.MaxURLLen)
	}
	if len(coverURL) > usecase.MaxURLLen {
		return fmt.Errorf("cover URL exceeds maximum URL length of %d", usecase.MaxURLLen)
	}
	return nil
}

func parsePrice(s string) (*float64, error) {
	if s == "" {
		return nil, nil
	}
	s = strings.Replace(s, ",", ".", 1)
	s = strings.ReplaceAll(s, " ", "")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, errors.New("неверный формат цены")
	}
	return &v, nil
}

// validateDescription — лимит описания подарка. Считаем символы, а не байты:
// описания пишут по-русски, и в 500 байт помещается вдвое меньше букв, чем
// показывает счётчик в форме.
func validateDescription(description string) error {
	if utf8.RuneCountInString(description) > entity.MaxPresentDescriptionLen {
		return fmt.Errorf("описание длиннее %d символов", entity.MaxPresentDescriptionLen)
	}
	return nil
}

// normalizeLinks чистит список магазинов: выбрасывает пустые строки, режет по
// лимиту и проверяет, что это ссылки с http(s).
//
// Схема важна: без неё "ozon.ru" превратится в относительную ссылку и уведёт
// гостя на несуществующую страницу самого вишлиста.
func normalizeLinks(links []string) ([]string, error) {
	cleaned := make([]string, 0, len(links))
	for _, raw := range links {
		link := strings.TrimSpace(raw)
		if link == "" {
			continue
		}

		parsed, err := url.Parse(link)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, fmt.Errorf("ссылка %q должна начинаться с http:// или https://", link)
		}
		cleaned = append(cleaned, link)
	}

	if len(cleaned) > entity.MaxPresentLinks {
		return nil, fmt.Errorf("не больше %d ссылок на подарок", entity.MaxPresentLinks)
	}
	if len(cleaned) == 0 {
		return nil, nil
	}
	return cleaned, nil
}

func normalizeType(t string) string {
	switch t {
	case "group", "multi":
		return t
	default:
		return "single"
	}
}

func guestPresentsVisible(w entity.Wishlist) bool {
	if w.BlocksVersion < 2 && len(w.Blocks) == 0 {
		return true
	}
	for _, b := range w.Blocks {
		if b.Type == "wishlist" && !b.Hidden && !b.IsSecret(time.Now()) {
			return true
		}
	}
	return false
}
func (uc *presentUseCase) assertGuestPresents(ctx context.Context, id uuid.UUID) error {
	p, err := uc.presentRepo.GetByID(ctx, id)
	if err != nil {
		return fmt.Errorf("present not found: %w", err)
	}
	w, err := uc.wishlistRepo.GetByID(ctx, p.WishlistID)
	if err != nil {
		return err
	}
	if !guestPresentsVisible(w) {
		return usecase.ErrForbidden
	}
	return nil
}
