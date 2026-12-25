package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"

	"github.com/photoqualy/photoqualy/internal/processor"
)

const (
	// MongoUsersCollection — коллекция состояния пользователей (активный профиль).
	MongoUsersCollection = "users"
	// MongoProfilesCollection — коллекция профилей обработки.
	MongoProfilesCollection = "profiles"

	mongoProfileIndexName = "uniq_user_profile"
)

// MongoStore — хранилище профилей в MongoDB. Поддерживает несколько
// экземпляров приложения, работающих с одной базой: состояние пользователей
// лежит в коллекции users, профили — в profiles.
type MongoStore struct {
	client   *mongo.Client
	users    *mongo.Collection
	profiles *mongo.Collection
}

// mongoUserDoc — документ коллекции users. _id — Telegram user ID.
type mongoUserDoc struct {
	UserID          int64     `bson:"_id"`
	ActiveProfileID string    `bson:"active_profile_id,omitempty"`
	CreatedAt       time.Time `bson:"created_at"`
	UpdatedAt       time.Time `bson:"updated_at"`
}

// mongoProfileDoc — документ коллекции profiles. _id — "<user_id>:<profile_id>".
// Settings хранится как BSON-документ с теми же именами полей, что и JSON
// профиля: при чтении он конвертируется в JSON и декодируется через
// processor.Settings.UnmarshalJSON, поэтому неполные старые документы
// дополняются значениями из defaults.json.
type mongoProfileDoc struct {
	DocID     string    `bson:"_id"`
	UserID    int64     `bson:"user_id"`
	ProfileID string    `bson:"profile_id"`
	Name      string    `bson:"name"`
	Settings  bson.Raw  `bson:"settings"`
	CreatedAt time.Time `bson:"created_at"`
	UpdatedAt time.Time `bson:"updated_at"`
}

var _ Store = (*MongoStore)(nil)

// NewMongoStore подключается к MongoDB, проверяет соединение и создаёт
// необходимые индексы. Закрывать хранилище нужно методом Close.
func NewMongoStore(ctx context.Context, uri, database string) (*MongoStore, error) {
	uri = strings.TrimSpace(uri)
	database = strings.TrimSpace(database)
	if uri == "" {
		return nil, errors.New("profile: пустой URI MongoDB")
	}
	if database == "" {
		return nil, errors.New("profile: пустое имя базы MongoDB")
	}

	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return nil, fmt.Errorf("profile: подключение к MongoDB: %w", err)
	}
	disconnect := func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = client.Disconnect(closeCtx)
	}

	if err := client.Ping(ctx, readpref.Primary()); err != nil {
		disconnect()
		return nil, fmt.Errorf("profile: проверка соединения с MongoDB: %w", err)
	}

	db := client.Database(database)
	store := &MongoStore{
		client:   client,
		users:    db.Collection(MongoUsersCollection),
		profiles: db.Collection(MongoProfilesCollection),
	}
	if err := store.ensureIndexes(ctx); err != nil {
		disconnect()
		return nil, err
	}
	return store, nil
}

func (s *MongoStore) ensureIndexes(ctx context.Context) error {
	_, err := s.profiles.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{
			{Key: "user_id", Value: 1},
			{Key: "profile_id", Value: 1},
		},
		Options: options.Index().SetUnique(true).SetName(mongoProfileIndexName),
	})
	if err != nil {
		return fmt.Errorf("profile: создание индексов MongoDB: %w", err)
	}
	return nil
}

// Close закрывает соединение с MongoDB.
func (s *MongoStore) Close(ctx context.Context) error {
	if s == nil || s.client == nil {
		return nil
	}
	if err := s.client.Disconnect(ctx); err != nil {
		return fmt.Errorf("profile: закрытие MongoDB: %w", err)
	}
	return nil
}

func mongoProfileDocID(userID int64, profileID string) string {
	return strconv.FormatInt(userID, 10) + ":" + profileID
}

func encodeMongoSettings(settings processor.Settings) (bson.Raw, error) {
	data, err := json.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("profile: сериализация настроек: %w", err)
	}
	var raw bson.Raw
	if err := bson.UnmarshalExtJSON(data, false, &raw); err != nil {
		return nil, fmt.Errorf("profile: преобразование настроек в BSON: %w", err)
	}
	return raw, nil
}

func decodeMongoSettings(raw bson.Raw) (processor.Settings, error) {
	if len(raw) == 0 {
		return processor.DefaultSettings().Clamp(), nil
	}
	data, err := bson.MarshalExtJSON(raw, false, false)
	if err != nil {
		return processor.Settings{}, fmt.Errorf("profile: преобразование настроек из BSON: %w", err)
	}
	var settings processor.Settings
	if err := json.Unmarshal(data, &settings); err != nil {
		return processor.Settings{}, fmt.Errorf("profile: разбор настроек профиля: %w", err)
	}
	return settings.Clamp(), nil
}

func profileToMongoDoc(p Profile) (mongoProfileDoc, error) {
	settings, err := encodeMongoSettings(p.Settings)
	if err != nil {
		return mongoProfileDoc{}, err
	}
	return mongoProfileDoc{
		DocID:     mongoProfileDocID(p.UserID, p.ID),
		UserID:    p.UserID,
		ProfileID: p.ID,
		Name:      p.Name,
		Settings:  settings,
		CreatedAt: p.CreatedAt,
		UpdatedAt: p.UpdatedAt,
	}, nil
}

func (d mongoProfileDoc) toProfile() (Profile, error) {
	settings, err := decodeMongoSettings(d.Settings)
	if err != nil {
		return Profile{}, err
	}
	return Profile{
		ID:        d.ProfileID,
		UserID:    d.UserID,
		Name:      d.Name,
		Settings:  settings,
		CreatedAt: d.CreatedAt,
		UpdatedAt: d.UpdatedAt,
	}, nil
}

func (s *MongoStore) List(ctx context.Context, userID int64) ([]Profile, error) {
	cursor, err := s.profiles.Find(ctx, bson.D{{Key: "user_id", Value: userID}})
	if err != nil {
		return nil, fmt.Errorf("profile: список профилей в MongoDB: %w", err)
	}
	defer func() { _ = cursor.Close(ctx) }()

	out := make([]Profile, 0)
	for cursor.Next(ctx) {
		var doc mongoProfileDoc
		if err := cursor.Decode(&doc); err != nil {
			return nil, fmt.Errorf("profile: чтение профиля из MongoDB: %w", err)
		}
		p, err := doc.toProfile()
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := cursor.Err(); err != nil {
		return nil, fmt.Errorf("profile: список профилей в MongoDB: %w", err)
	}
	sortProfiles(out)
	return out, nil
}

func (s *MongoStore) Get(ctx context.Context, userID int64, profileID string) (Profile, error) {
	var doc mongoProfileDoc
	err := s.profiles.FindOne(ctx, bson.D{{Key: "_id", Value: mongoProfileDocID(userID, profileID)}}).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Profile{}, ErrNotFound
	}
	if err != nil {
		return Profile{}, fmt.Errorf("profile: чтение профиля из MongoDB: %w", err)
	}
	return doc.toProfile()
}

func (s *MongoStore) Put(ctx context.Context, p Profile) error {
	doc, err := profileToMongoDoc(p)
	if err != nil {
		return err
	}
	_, err = s.profiles.UpdateOne(ctx,
		bson.D{{Key: "_id", Value: doc.DocID}},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "user_id", Value: doc.UserID},
			{Key: "profile_id", Value: doc.ProfileID},
			{Key: "name", Value: doc.Name},
			{Key: "settings", Value: doc.Settings},
			{Key: "created_at", Value: doc.CreatedAt},
			{Key: "updated_at", Value: doc.UpdatedAt},
		}}},
		options.UpdateOne().SetUpsert(true),
	)
	if err != nil {
		return fmt.Errorf("profile: сохранение профиля в MongoDB: %w", err)
	}
	return nil
}

func (s *MongoStore) Delete(ctx context.Context, userID int64, profileID string) error {
	res, err := s.profiles.DeleteOne(ctx, bson.D{{Key: "_id", Value: mongoProfileDocID(userID, profileID)}})
	if err != nil {
		return fmt.Errorf("profile: удаление профиля из MongoDB: %w", err)
	}
	if res.DeletedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *MongoStore) ActiveID(ctx context.Context, userID int64) (string, error) {
	var doc mongoUserDoc
	err := s.users.FindOne(ctx,
		bson.D{{Key: "_id", Value: userID}},
		options.FindOne().SetProjection(bson.D{{Key: "active_profile_id", Value: 1}}),
	).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("profile: чтение активного профиля из MongoDB: %w", err)
	}
	return doc.ActiveProfileID, nil
}

func (s *MongoStore) SetActiveID(ctx context.Context, userID int64, profileID string) error {
	now := time.Now().UTC()
	_, err := s.users.UpdateOne(ctx,
		bson.D{{Key: "_id", Value: userID}},
		bson.D{
			{Key: "$set", Value: bson.D{
				{Key: "active_profile_id", Value: profileID},
				{Key: "updated_at", Value: now},
			}},
			{Key: "$setOnInsert", Value: bson.D{
				{Key: "created_at", Value: now},
			}},
		},
		options.UpdateOne().SetUpsert(true),
	)
	if err != nil {
		return fmt.Errorf("profile: сохранение активного профиля в MongoDB: %w", err)
	}
	return nil
}
