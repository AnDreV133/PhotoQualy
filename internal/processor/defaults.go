package processor

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

// defaultsJSON — настройки по умолчанию в отдельном файле. Они вшиваются в
// бинарник при сборке и служат базой для профилей: если в профиле
// пользователя настройка не задана, берётся значение отсюда.
//
//go:embed defaults.json
var defaultsJSON []byte

// defaultSettings загружается один раз при инициализации пакета.
var defaultSettings = mustLoadDefaultSettings()

func mustLoadDefaultSettings() Settings {
	// plainSettings не имеет метода UnmarshalJSON, чтобы не было рекурсии
	// при загрузке самого файла defaults.json.
	type plainSettings Settings
	var plain plainSettings
	if err := json.Unmarshal(defaultsJSON, &plain); err != nil {
		panic(fmt.Sprintf("processor: некорректный defaults.json: %v", err))
	}
	s := Settings(plain)
	if err := s.Validate(); err != nil {
		panic(fmt.Sprintf("processor: некорректные значения в defaults.json: %v", err))
	}
	return s
}

// DefaultSettings возвращает копию базовых настроек из defaults.json:
// умное кадрирование по третям → уменьшение до 4096 px по длинной стороне →
// нормализация → шумоподавление → цвет → резкость. Значения подобраны так,
// чтобы не пережигать кадр и проходить quality gate на типовых фотографиях.
func DefaultSettings() Settings {
	return defaultSettings
}

// UnmarshalJSON восстанавливает настройки из JSON поверх значений по
// умолчанию: заданные в JSON поля переопределяют defaults.json, отсутствующие
// (например, в профилях старого формата) остаются со значениями по умолчанию.
func (s *Settings) UnmarshalJSON(data []byte) error {
	type plainSettings Settings
	merged := plainSettings(DefaultSettings())
	if err := json.Unmarshal(data, &merged); err != nil {
		return err
	}
	*s = Settings(merged)
	return nil
}
