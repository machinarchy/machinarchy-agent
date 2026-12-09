package configv1

import (
	"encoding/json"
	"regexp"
	"strconv"
)

var (
	itemIDPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9_.-]*[a-z0-9])?$`)
	uuidPattern   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// validItemID follows the name rule of the controller's named resources: an id
// may not look like a resource ID.
func validItemID(id string) bool {
	return len(id) <= MaxItemIDLength && itemIDPattern.MatchString(id) && !uuidPattern.MatchString(id)
}

// shownID is the item id an error may carry.
func shownID(id string) string {
	if validItemID(id) {
		return id
	}
	return ""
}

func itemPointer(index int) string { return "/items/" + strconv.Itoa(index) }

// DecodeDocument reads one JSON document of at most MaxSubmittedBytes. It
// refuses unknown fields, wrong JSON types, duplicate keys, trailing data,
// nesting beyond MaxDepth and more than MaxItems items. Item specs are not
// checked here: call Validate on the result. The error is an Errors.
func DecodeDocument(data []byte) (Document, error) {
	var errs Errors
	if code := check(data, MaxDepth); code != "" {
		errs.add("", "", code)
		return Document{}, errs
	}
	fields, ok := object(data)
	if !ok {
		errs.add("", "", CodeInvalidType)
		return Document{}, errs
	}
	unknown(fields, &errs, "", "", "apiVersion", "items")
	var document Document
	if raw, present := fields["apiVersion"]; present {
		if document.APIVersion, ok = text(raw); !ok {
			errs.add("", "/apiVersion", CodeInvalidType)
		}
	}
	if raw, present := fields["items"]; present {
		items, isArray := array(raw)
		switch {
		case !isArray:
			errs.add("", "/items", CodeInvalidType)
		case len(items) > MaxItems:
			errs.add("", "/items", CodeTooManyItems)
		default:
			document.Items = make([]Item, len(items))
			for i, item := range items {
				document.Items[i] = decodeItem(item, &errs, itemPointer(i))
			}
		}
	}
	if len(errs) > 0 {
		return Document{}, errs
	}
	return document, nil
}

func decodeItem(raw json.RawMessage, errs *Errors, pointer string) Item {
	fields, ok := object(raw)
	if !ok {
		errs.add("", pointer, CodeInvalidType)
		return Item{}
	}
	item := Item{Spec: fields["spec"]}
	rawID, hasID := fields["id"]
	id, idIsText := text(rawID)
	item.ID = id
	if hasID && !idIsText {
		errs.add("", pointer+"/id", CodeInvalidType)
	}
	if rawType, present := fields["type"]; present {
		if item.Type, ok = text(rawType); !ok {
			errs.add(shownID(id), pointer+"/type", CodeInvalidType)
		}
	}
	if raw, present := fields["requires"]; present {
		item.Requires = decodeRequires(raw, errs, shownID(id), pointer+"/requires")
	}
	unknown(fields, errs, shownID(id), pointer, "id", "type", "spec", "requires")
	return item
}

// Validate checks the document and every item spec. The error is an Errors, or
// nil. It does not compare target keys.
func (d *Document) Validate() error {
	var errs Errors
	switch d.APIVersion {
	case APIVersion:
	case "":
		errs.add("", "/apiVersion", CodeRequired)
		return errs
	default:
		// Nothing else can be judged by the rules of another version.
		errs.add("", "/apiVersion", CodeUnsupportedItem)
		return errs
	}
	switch {
	case len(d.Items) == 0:
		errs.add("", "/items", CodeRequired)
	case len(d.Items) > MaxItems:
		errs.add("", "/items", CodeTooManyItems)
		return errs
	}
	seen := map[string]bool{}
	for i, item := range d.Items {
		pointer, id := itemPointer(i), shownID(item.ID)
		switch {
		case item.ID == "":
			errs.add("", pointer+"/id", CodeRequired)
		case id == "":
			errs.add("", pointer+"/id", CodeInvalidValue)
		case seen[id]:
			errs.add(id, pointer+"/id", CodeDuplicateID)
		default:
			seen[id] = true
		}
		switch item.Type {
		case TypeFile, TypeDirectory, TypePackage, TypeService, TypeUser, TypeGroup:
		case "":
			errs.add(id, pointer+"/type", CodeRequired)
			continue
		default:
			errs.add(id, pointer+"/type", CodeUnsupportedItem)
			continue
		}
		if len(item.Spec) == 0 {
			errs.add(id, pointer+"/spec", CodeRequired)
			continue
		}
		var refused Errors
		switch item.Type {
		case TypeDirectory:
			_, refused = parseDirectorySpec(item.Spec)
		case TypePackage:
			_, refused = parsePackageSpec(item.Spec)
		case TypeService:
			_, refused = parseServiceSpec(item.Spec)
		case TypeUser:
			_, refused = parseUserSpec(item.Spec)
		case TypeGroup:
			_, refused = parseGroupSpec(item.Spec)
		default:
			_, refused = parseFileSpec(item.Spec)
		}
		for _, refusal := range refused {
			errs.add(id, pointer+"/spec"+refusal.Field, refusal.Code)
		}
	}
	ids, requires := make([]string, len(d.Items)), make([][]string, len(d.Items))
	for i, item := range d.Items {
		ids[i], requires[i] = item.ID, item.Requires
	}
	checkRequires(ids, requires, &errs)
	return errs.result()
}

// TargetKey identifies what an item manages. Two items conflict when namespace
// and key are equal byte for byte, whatever their types. The error is an Errors.
func TargetKey(item Item) (namespace, key string, err error) {
	switch item.Type {
	case TypeFile:
		spec, err := ParseFileSpec(item.Spec)
		if err != nil {
			return "", "", err
		}
		return NamespacePath, spec.Path, nil
	case TypeDirectory:
		spec, err := ParseDirectorySpec(item.Spec)
		if err != nil {
			return "", "", err
		}
		return NamespacePath, spec.Path, nil
	case TypePackage:
		spec, err := ParsePackageSpec(item.Spec)
		if err != nil {
			return "", "", err
		}
		return NamespacePackage, spec.Name, nil
	case TypeService:
		spec, err := ParseServiceSpec(item.Spec)
		if err != nil {
			return "", "", err
		}
		return NamespaceService, spec.Name, nil
	case TypeUser:
		spec, err := ParseUserSpec(item.Spec)
		if err != nil {
			return "", "", err
		}
		return NamespaceUser, spec.Name, nil
	case TypeGroup:
		spec, err := ParseGroupSpec(item.Spec)
		if err != nil {
			return "", "", err
		}
		return NamespaceGroup, spec.Name, nil
	default:
		return "", "", Errors{{ItemID: shownID(item.ID), Field: "/type", Code: CodeUnsupportedItem}}
	}
}
