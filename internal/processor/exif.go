package processor

import (
	"bytes"
	"encoding/binary"
)

// jpegOrientation читает тег Orientation (0x0112) из APP1/EXIF JPEG-файла.
// При любой ошибке или отсутствии тега возвращает 1 (нормальная ориентация).
func jpegOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	// Идём по маркерам до Start Of Frame / Start Of Scan: EXIF-сегмент (APP1)
	// должен встретиться раньше данных изображения.
	pos := 2
	for pos+4 <= len(data) {
		if data[pos] != 0xFF {
			return 1
		}
		marker := data[pos+1]
		if marker == 0xFF { // заполняющие байты
			pos++
			continue
		}
		if marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			pos += 2
			continue
		}
		if marker == 0xDA || marker == 0xD9 { // начало сжатых данных / конец файла
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(data[pos+2 : pos+4]))
		if segLen < 2 || pos+2+segLen > len(data) {
			return 1
		}
		payload := data[pos+4 : pos+2+segLen]
		if marker == 0xE1 {
			if o, ok := orientationFromEXIF(payload); ok {
				return o
			}
		}
		pos += 2 + segLen
	}
	return 1
}

// orientationFromEXIF разбирает полезную нагрузку APP1: "Exif\0\0" + TIFF.
func orientationFromEXIF(payload []byte) (int, bool) {
	const exifHeader = "Exif\x00\x00"
	if len(payload) < len(exifHeader)+8 || !bytes.HasPrefix(payload, []byte(exifHeader)) {
		return 0, false
	}
	tiff := payload[len(exifHeader):]

	var order binary.ByteOrder
	switch {
	case tiff[0] == 'I' && tiff[1] == 'I':
		order = binary.LittleEndian
	case tiff[0] == 'M' && tiff[1] == 'M':
		order = binary.BigEndian
	default:
		return 0, false
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return 0, false
	}
	ifdOffset := int(order.Uint32(tiff[4:8]))
	if ifdOffset < 8 || ifdOffset+2 > len(tiff) {
		return 0, false
	}
	entries := int(order.Uint16(tiff[ifdOffset : ifdOffset+2]))
	pos := ifdOffset + 2
	for i := 0; i < entries; i++ {
		if pos+12 > len(tiff) {
			return 0, false
		}
		tag := order.Uint16(tiff[pos : pos+2])
		typ := order.Uint16(tiff[pos+2 : pos+4])
		count := order.Uint32(tiff[pos+4 : pos+8])
		if tag == 0x0112 && typ == 3 && count == 1 { // SHORT, одно значение
			val := int(order.Uint16(tiff[pos+8 : pos+10]))
			if val >= 1 && val <= 8 {
				return val, true
			}
			return 0, false
		}
		pos += 12
	}
	return 0, false
}
