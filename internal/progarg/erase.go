package progarg

import (
	"errors"
	"fmt"
)

// ConfirmEraseAll is the confirmation of an erase that covers the whole flash.
const ConfirmEraseAll = "erase-entire-chip"

// EraseConfirmed is for programmers that erase a range on the backup alone:
// when the range is the whole flash, confirm must say so, and only then.
func EraseConfirmed(args map[string]any, whole bool) error {
	switch v, given := args["confirm"]; {
	case whole && v != ConfirmEraseAll:
		return fmt.Errorf("this range is the whole flash: erasing it needs confirm=%q", ConfirmEraseAll)
	case !whole && given:
		return errors.New("this range is not the whole flash: erasing it takes no confirm")
	}
	return nil
}
