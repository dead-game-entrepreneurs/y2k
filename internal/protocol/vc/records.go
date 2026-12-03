package vc

import "encoding/binary"

const (
	recordCountSize = 4
	recordRowSize   = 16
	recordFieldSize = 12
)

type RecordRow struct {
	Scope    uint32
	PlayerID uint64
	Fields   []RecordField
}

type RecordField struct {
	ID    uint16
	Type  uint16
	Value uint64
}

// DecodeRecordQuery keeps the requested row and field order. The value slots in
// a query are placeholders. Only the server fills them in a reply.
func DecodeRecordQuery(payload []byte) ([]RecordRow, bool) {
	if len(payload) < recordCountSize {
		return nil, false
	}
	rowCount := binary.LittleEndian.Uint32(payload)
	payload = payload[recordCountSize:]
	if rowCount > uint32(len(payload)/recordRowSize) {
		return nil, false
	}
	rows := make([]RecordRow, rowCount)
	for i := range rows {
		if len(payload) < recordRowSize {
			return nil, false
		}
		row := &rows[i]
		row.Scope = binary.LittleEndian.Uint32(payload)
		row.PlayerID = binary.LittleEndian.Uint64(payload[4:])
		fieldCount := binary.LittleEndian.Uint32(payload[12:])
		payload = payload[recordRowSize:]
		if fieldCount > uint32(len(payload)/recordFieldSize) {
			return nil, false
		}
		row.Fields = make([]RecordField, fieldCount)
		for j := range row.Fields {
			row.Fields[j] = RecordField{
				ID:   binary.LittleEndian.Uint16(payload),
				Type: binary.LittleEndian.Uint16(payload[2:]),
			}
			payload = payload[recordFieldSize:]
		}
	}
	return rows, len(payload) == 0
}

func EncodeRecordReply(rows []RecordRow) []byte {
	reply := binary.LittleEndian.AppendUint32(nil, uint32(len(rows)))
	for _, row := range rows {
		reply = binary.LittleEndian.AppendUint32(reply, row.Scope)
		reply = binary.LittleEndian.AppendUint64(reply, row.PlayerID)
		reply = binary.LittleEndian.AppendUint32(reply, uint32(len(row.Fields)))
		for _, field := range row.Fields {
			reply = binary.LittleEndian.AppendUint16(reply, field.ID)
			reply = binary.LittleEndian.AppendUint16(reply, field.Type)
			reply = binary.LittleEndian.AppendUint64(reply, field.Value)
		}
	}
	return reply
}

// DecodeRecordUpdateRow reads the fields following a record update's type.
// A report can contain another update immediately after this row.
func DecodeRecordUpdateRow(payload []byte) (RecordRow, []byte, bool) {
	const header = 20
	if len(payload) < header || binary.LittleEndian.Uint32(payload[12:]) != 0 {
		return RecordRow{}, nil, false
	}
	count := binary.LittleEndian.Uint32(payload[16:])
	if count > 70 || count > uint32((len(payload)-header)/recordFieldSize) {
		return RecordRow{}, nil, false
	}
	row := RecordRow{
		PlayerID: binary.LittleEndian.Uint64(payload),
		Scope:    binary.LittleEndian.Uint32(payload[8:]),
		Fields:   make([]RecordField, count),
	}
	payload = payload[header:]
	for i := range row.Fields {
		row.Fields[i] = RecordField{
			ID:    binary.LittleEndian.Uint16(payload),
			Type:  binary.LittleEndian.Uint16(payload[2:]),
			Value: binary.LittleEndian.Uint64(payload[4:]),
		}
		payload = payload[recordFieldSize:]
	}
	return row, payload, true
}
