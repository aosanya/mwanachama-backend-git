package models

import (
	"context"
	"fmt"
	"reflect"

	"gorm.io/gorm/schema"
)

func init() {
	schema.RegisterSerializer("null_when_empty", nullWhenEmpty{})
}

type nullWhenEmpty struct{}

func (nullWhenEmpty) Value(_ context.Context, _ *schema.Field, _ reflect.Value, value any) (any, error) {
	if value == "" {
		return nil, nil
	}
	return value, nil
}

func (nullWhenEmpty) Scan(ctx context.Context, field *schema.Field, row reflect.Value, stored any) error {
	text := ""
	switch value := stored.(type) {
	case nil:
	case string:
		text = value
	case []byte:
		text = string(value)
	default:
		return fmt.Errorf("read %s: unexpected %T", field.Name, stored)
	}
	field.ReflectValueOf(ctx, row).SetString(text)
	return nil
}
