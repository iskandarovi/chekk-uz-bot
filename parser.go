package main

import (
	"regexp"
	"strconv"
	"strings"
)

type ReceiptItem struct {
	Name  string
	Price int64
}

// Uch xonali minglik guruhlarini va oddiy summalarni topadi.
var amountPattern = regexp.MustCompile(`(?i)(?:[0-9]{1,3}(?:[ \x{00a0}][0-9]{3})+|[0-9]{1,3}(?:[,.][0-9]{3})+|[0-9]{2,})(?:[,.][0-9]{1,2})?`)

func parseReceipt(text string) ([]ReceiptItem, int64) {
	lines := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	var items []ReceiptItem
	var total int64
	totalWords := []string{"итого", "jami", "жами", "total", "к оплате", "сумма к оплате", "yakuniy summa", "to'lov summasi", "to‘lov summasi", "жами сумма"}
	skipWords := []string{"инн", "inn", "фискал", "кассир", "дата", "sana", "время", "манзил", "адрес", "телефон", "скидка", "chegirma", "штрих", "barcode", "qr", "карта", "нақд", "naqd", "terminal", "терминал", "чек №", "чек n", "узкард", "humo", "идентификатор"}
	for _, original := range lines {
		line := strings.TrimSpace(original)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		amounts := findAmounts(line)
		if len(amounts) == 0 {
			continue
		}
		lastAmount := amounts[len(amounts)-1]
		isTotal := false
		for _, word := range totalWords {
			if strings.Contains(lower, word) {
				isTotal = true
				break
			}
		}
		if isTotal {
			if lastAmount.Value > total {
				total = lastAmount.Value
			}
			continue
		}
		shouldSkip := false
		for _, word := range skipWords {
			if strings.Contains(lower, word) {
				shouldSkip = true
				break
			}
		}
		if shouldSkip {
			continue
		}
		// Uzun raqamlar (shtrix-kod/telefon/identifikator) va faqat raqamli qatorlar mahsulot hisoblanmaydi.
		name := cleanItemName(line, lastAmount.Raw)
		if name == "" {
			continue
		}
		price := lastAmount.Value
		if price <= 0 || price > 1_000_000_000 {
			continue
		}
		items = append(items, ReceiptItem{Name: name, Price: price})
	}
	return deduplicateItems(items), total
}

type parsedAmount struct {
	Raw   string
	Value int64
}

func findAmounts(line string) []parsedAmount {
	matches := amountPattern.FindAllString(line, -1)
	var out []parsedAmount
	for _, m := range matches {
		n := parseMoney(m)
		if n > 0 && n <= 1_000_000_000 {
			out = append(out, parsedAmount{Raw: m, Value: n})
		}
	}
	return out
}

func cleanItemName(line, amount string) string {
	loc := strings.LastIndex(line, amount)
	if loc < 0 {
		return ""
	}
	name := strings.TrimSpace(line[:loc])
	name = strings.Trim(name, "-:;.,*• ")
	name = strings.Join(strings.Fields(name), " ")
	if len([]rune(name)) < 2 || len([]rune(name)) > 100 {
		return ""
	}
	// Faqat raqam, tinish belgisi yoki qisqa birlik qolgan bo‘lsa, mahsulot deb olmaymiz.
	letters := 0
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= 'А' && r <= 'я') || (r >= 'а' && r <= 'я') || (r >= 'ў' && r <= 'ў') || (r >= 'қ' && r <= 'қ') || (r >= 'ғ' && r <= 'ғ') {
			letters++
		}
	}
	if letters < 2 {
		return ""
	}
	return name
}

func deduplicateItems(items []ReceiptItem) []ReceiptItem {
	seen := map[string]bool{}
	out := make([]ReceiptItem, 0, len(items))
	for _, item := range items {
		key := strings.ToLower(item.Name) + "|" + strconv.FormatInt(item.Price, 10)
		if !seen[key] {
			seen[key] = true
			out = append(out, item)
		}
	}
	return out
}

func parseMoney(value string) int64 {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "\u00a0", "")
	value = strings.ReplaceAll(value, " ", "")
	value = strings.Trim(value, ".,")
	if value == "" {
		return 0
	}
	// Cheklarda UZS odatda butun so‘m ko‘rinishida. Uch xonali guruh ajratgichlari minglik deb olinadi.
	if strings.Contains(value, ",") && strings.Contains(value, ".") {
		if strings.LastIndex(value, ",") > strings.LastIndex(value, ".") {
			value = strings.ReplaceAll(value, ".", "")
			value = value[:strings.LastIndex(value, ",")]
		} else {
			value = strings.ReplaceAll(value, ",", "")
			value = value[:strings.LastIndex(value, ".")]
		}
	} else if strings.ContainsAny(value, ",.") {
		sep := ","
		if strings.Contains(value, ".") {
			sep = "."
		}
		parts := strings.Split(value, sep)
		if len(parts) == 2 && len(parts[1]) == 3 {
			value = parts[0] + parts[1]
		} else if len(parts) == 2 && (len(parts[1]) == 1 || len(parts[1]) == 2) {
			value = parts[0]
		} else {
			value = strings.Join(parts, "")
		}
	}
	if value == "" {
		return 0
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}