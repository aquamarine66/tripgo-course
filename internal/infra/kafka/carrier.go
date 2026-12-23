package kafka

import (
	"strings"

	"github.com/twmb/franz-go/pkg/kgo"
)

// адаптер заголовков kafka под TextMapCarrier для передачи W3C TraceContext
type HeaderCarrier struct {
	Headers *[]kgo.RecordHeader
}

// достаём значение заголовка без учёта регистра ключа
func (c *HeaderCarrier) Get(key string) string {
	if c == nil || c.Headers == nil {
		return ""
	}
	for _, h := range *c.Headers {
		if strings.EqualFold(h.Key, key) {
			return string(h.Value)
		}
	}
	return ""
}

// записываем или обновляем заголовок в срезе kafka-заголовков
func (c *HeaderCarrier) Set(key, val string) {
	if c == nil || c.Headers == nil {
		return
	}
	for i := range *c.Headers {
		if strings.EqualFold((*c.Headers)[i].Key, key) {
			(*c.Headers)[i].Value = []byte(val)
			return
		}
	}
	*c.Headers = append(*c.Headers, kgo.RecordHeader{
		Key:   key,
		Value: []byte(val),
	})
}

// перечисляем все ключи заголовков сообщения
func (c *HeaderCarrier) Keys() []string {
	if c == nil || c.Headers == nil {
		return nil
	}
	keys := make([]string, 0, len(*c.Headers))
	for _, h := range *c.Headers {
		keys = append(keys, h.Key)
	}
	return keys
}
