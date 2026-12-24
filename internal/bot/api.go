// Package bot — транспортный слой Telegram: приём сообщений и альбомов,
// скачивание файлов, запуск пакетной обработки и отправка PNG-результатов.
package bot

import (
	"context"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// API — методы Telegram Bot API, которые использует бот. Интерфейс позволяет
// подменять транспорт в тестах; его реализует *tg.Bot.
type API interface {
	SendMessage(ctx context.Context, params *tg.SendMessageParams) (*models.Message, error)
	EditMessageText(ctx context.Context, params *tg.EditMessageTextParams) (*models.Message, error)
	SendDocument(ctx context.Context, params *tg.SendDocumentParams) (*models.Message, error)
	SendMediaGroup(ctx context.Context, params *tg.SendMediaGroupParams) ([]*models.Message, error)
	SendChatAction(ctx context.Context, params *tg.SendChatActionParams) (bool, error)
	GetFile(ctx context.Context, params *tg.GetFileParams) (*models.File, error)
	FileDownloadLink(f *models.File) string
}

var _ API = (*tg.Bot)(nil)
