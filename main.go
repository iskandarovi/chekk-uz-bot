package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/joho/godotenv"
	_ "github.com/mattn/go-sqlite3"
)

const (
	btnAnalyze    = "📸 Chekni tahlil qilish"
	btnStats      = "📊 Xarajatlarim"
	btnHistory    = "🧾 Cheklar tarixi"
	btnHelp       = "ℹ️ Yordam"
	maxImageBytes = 20 << 20
)

var (
	bot        *tgbotapi.BotAPI
	db         *sql.DB
	tashkent   *time.Location
	ocrLang    string
	httpClient = &http.Client{Timeout: 35 * time.Second}
)

type PendingReceipt struct {
	ID      int64
	Total   int64
	Items   []ReceiptItem
	RawText string
}

func main() {
	if err := godotenv.Load(); err != nil {
		log.Println(".env topilmadi; muhit o‘zgaruvchilaridan foydalaniladi")
	}
	token := strings.TrimSpace(os.Getenv("BOT_TOKEN"))
	if token == "" {
		log.Fatal("BOT_TOKEN topilmadi. .env faylini tekshiring")
	}

	var err error
	tashkent, err = time.LoadLocation("Asia/Tashkent")
	if err != nil {
		log.Fatal("Toshkent vaqt zonasini yuklab bo‘lmadi: ", err)
	}

	db, err = sql.Open("sqlite3", "file:receipts.db?_foreign_keys=on&_busy_timeout=5000&_journal_mode=WAL")
	if err != nil {
		log.Fatal("SQLite ochilmadi: ", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	if err := db.Ping(); err != nil {
		log.Fatal("SQLite bilan bog‘lanib bo‘lmadi: ", err)
	}
	if err := createTables(); err != nil {
		log.Fatal("Jadvallarni tayyorlashda xato: ", err)
	}

	ocrLang = getOCRLanguages()
	if ocrLang == "" {
		log.Println("OGOHLANTIRISH: Tesseract til paketlari topilmadi")
	}

	bot, err = tgbotapi.NewBotAPI(token)
	if err != nil {
		log.Fatal("Telegram bot ishga tushmadi: ", err)
	}
	log.Printf("@%s ishga tushdi. OCR tillari: %s", bot.Self.UserName, ocrLang)

	updates := tgbotapi.NewUpdate(0)
	updates.Timeout = 60
	for update := range bot.GetUpdatesChan(updates) {
		if update.CallbackQuery != nil {
			handleCallback(update.CallbackQuery)
			continue
		}
		if update.Message == nil || update.Message.From == nil {
			continue
		}
		if update.Message.IsCommand() {
			switch update.Message.Command() {
			case "start":
				sendMenu(update.Message.Chat.ID, "Assalomu alaykum! 👋\n\nChek rasmini yuboring — mahsulotlar va jami summani ajratishga harakat qilaman. Natija saqlanishidan oldin siz tasdiqlaysiz.")
			case "cancel":
				sendMessage(update.Message.Chat.ID, "Amal bekor qilindi. Menyudan foydalanishingiz mumkin.")
			default:
				sendMessage(update.Message.Chat.ID, "Buyruq topilmadi. /start ni bosing.")
			}
			continue
		}
		if len(update.Message.Photo) > 0 {
			analyzeReceipt(update.Message.From.ID, update.Message.Chat.ID, update.Message.Photo[len(update.Message.Photo)-1].FileID)
			continue
		}
		if update.Message.Document != nil && isImageDocument(update.Message.Document.MimeType) {
			analyzeReceipt(update.Message.From.ID, update.Message.Chat.ID, update.Message.Document.FileID)
			continue
		}
		switch update.Message.Text {
		case btnAnalyze:
			sendMessage(update.Message.Chat.ID, "📸 Chek rasmini foto yoki rasm fayli sifatida yuboring.")
		case btnStats:
			showStatistics(update.Message.From.ID, update.Message.Chat.ID)
		case btnHistory:
			showHistory(update.Message.From.ID, update.Message.Chat.ID)
		case btnHelp:
			sendMessage(update.Message.Chat.ID, "ℹ️ FOYDALANISH\n\n1. Chek rasmini yuboring.\n2. Bot OCR orqali matnni o‘qiydi.\n3. Aniqlangan mahsulot va summani tekshiring.\n4. To‘g‘ri bo‘lsa tasdiqlang.\n5. Shubhali natijani tasdiqlamang — qayta, tiniqroq rasm yuboring.\n\nEslatma: OCR xato qilishi mumkin, shuning uchun tasdiqlashdan oldin summani tekshiring.")
		default:
			sendMessage(update.Message.Chat.ID, "Menyudan foydalaning yoki chek rasmini yuboring. /start")
		}
	}
}

func createTables() error {
	queries := []string{
		`CREATE TABLE IF NOT EXISTS receipts (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL, total INTEGER NOT NULL CHECK(total > 0), raw_text TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS receipt_items (id INTEGER PRIMARY KEY AUTOINCREMENT, receipt_id INTEGER NOT NULL, name TEXT NOT NULL, price INTEGER NOT NULL CHECK(price >= 0), FOREIGN KEY(receipt_id) REFERENCES receipts(id) ON DELETE CASCADE)`,
		`CREATE TABLE IF NOT EXISTS pending_receipts (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL, total INTEGER NOT NULL CHECK(total > 0), raw_text TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS pending_items (id INTEGER PRIMARY KEY AUTOINCREMENT, pending_id INTEGER NOT NULL, name TEXT NOT NULL, price INTEGER NOT NULL CHECK(price >= 0), FOREIGN KEY(pending_id) REFERENCES pending_receipts(id) ON DELETE CASCADE)`,
		`CREATE INDEX IF NOT EXISTS idx_receipts_user_date ON receipts(user_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_items_receipt ON receipt_items(receipt_id)`,
		`CREATE INDEX IF NOT EXISTS idx_pending_user ON pending_receipts(user_id, id)`,
	}
	for _, q := range queries {
		if _, err := db.Exec(q); err != nil {
			return err
		}
	}
	// Eski versiyadagi receipts jadvaliga raw_text ustunini xavfsiz qo‘shish.
	rows, err := db.Query(`PRAGMA table_info(receipts)`)
	if err != nil {
		return err
	}
	hasRaw := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var def sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "raw_text" {
			hasRaw = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if !hasRaw {
		if _, err := db.Exec(`ALTER TABLE receipts ADD COLUMN raw_text TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	return nil
}

func isImageDocument(mime string) bool { return strings.HasPrefix(strings.ToLower(mime), "image/") }

func sendMessage(chatID int64, text string) {
	msg := tgbotapi.NewMessage(chatID, text)
	msg.DisableWebPagePreview = true
	if _, err := bot.Send(msg); err != nil {
		log.Printf("Xabar yuborilmadi chat=%d: %v", chatID, err)
	}
}

func sendMenu(chatID int64, text string) {
	keyboard := tgbotapi.NewReplyKeyboard(
		tgbotapi.NewKeyboardButtonRow(tgbotapi.NewKeyboardButton(btnAnalyze), tgbotapi.NewKeyboardButton(btnStats)),
		tgbotapi.NewKeyboardButtonRow(tgbotapi.NewKeyboardButton(btnHistory), tgbotapi.NewKeyboardButton(btnHelp)),
	)
	keyboard.ResizeKeyboard = true
	msg := tgbotapi.NewMessage(chatID, text)
	msg.ReplyMarkup = keyboard
	if _, err := bot.Send(msg); err != nil {
		log.Printf("Menyu yuborilmadi: %v", err)
	}
}

func getOCRLanguages() string {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tesseract", "--list-langs").Output()
	if err != nil {
		log.Printf("Tesseract mavjud emas yoki ishga tushmadi: %v", err)
		return ""
	}
	available := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		lang := strings.TrimSpace(line)
		if lang != "" && !strings.Contains(strings.ToLower(lang), "available languages") {
			available[lang] = true
		}
	}
	var selected []string
	for _, lang := range []string{"uzb", "rus", "eng"} {
		if available[lang] {
			selected = append(selected, lang)
		}
	}
	return strings.Join(selected, "+")
}

func analyzeReceipt(userID, chatID int64, fileID string) {
	if ocrLang == "" {
		sendMessage(chatID, "❌ Tesseract til paketlari topilmadi. Kompyuter/serverda Tesseract va kerakli til paketlarini o‘rnating.")
		return
	}
	sendMessage(chatID, "⏳ Chek o‘qilmoqda. Biroz kuting...")
	fileURL, err := bot.GetFileDirectURL(fileID)
	if err != nil {
		sendMessage(chatID, "❌ Telegramdan rasm manzilini olib bo‘lmadi.")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
	if err != nil {
		sendMessage(chatID, "❌ Rasm so‘rovini yaratib bo‘lmadi.")
		return
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		sendMessage(chatID, "❌ Rasmni yuklab bo‘lmadi.")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		sendMessage(chatID, "❌ Telegram rasmni bermadi. Qayta yuboring.")
		return
	}
	if resp.ContentLength > maxImageBytes {
		sendMessage(chatID, "❌ Rasm hajmi 20 MB dan katta. Kichikroq rasm yuboring.")
		return
	}
	tmp, err := os.CreateTemp("", "chekk-*.img")
	if err != nil {
		sendMessage(chatID, "❌ Vaqtinchalik fayl yaratilmadi.")
		return
	}
	path := tmp.Name()
	defer os.Remove(path)
	written, copyErr := io.Copy(tmp, io.LimitReader(resp.Body, maxImageBytes+1))
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil {
		sendMessage(chatID, "❌ Rasmni saqlashda xato.")
		return
	}
	if written > maxImageBytes {
		sendMessage(chatID, "❌ Rasm hajmi 20 MB dan katta. Kichikroq rasm yuboring.")
		return
	}
	if written == 0 {
		sendMessage(chatID, "❌ Bo‘sh rasm fayli olindi.")
		return
	}
	ocrCtx, ocrCancel := context.WithTimeout(context.Background(), 70*time.Second)
	defer ocrCancel()
	cmd := exec.CommandContext(ocrCtx, "tesseract", path, "stdout", "-l", ocrLang, "--psm", "6")
	output, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			log.Printf("Tesseract: %s", string(ee.Stderr))
		}
		sendMessage(chatID, "❌ Rasmni o‘qishda xato. Rasm tiniq va yorug‘ ekanini tekshiring.")
		return
	}
	raw := strings.TrimSpace(string(output))
	if raw == "" {
		sendMessage(chatID, "Rasmda o‘qiladigan matn topilmadi. Tiniqroq rasm yuboring.")
		return
	}
	items, total := parseReceipt(raw)
	if total <= 0 {
		sendMessage(chatID, "⚠️ Jami summani ishonchli topa olmadim. Chek saqlanmadi.\n\nOCR o‘qigan matn:\n"+truncateText(raw, 3000))
		return
	}
	id, err := createPending(userID, total, items, raw)
	if err != nil {
		log.Printf("Pending chek saqlanmadi: %v", err)
		sendMessage(chatID, "❌ Chekni vaqtincha saqlashda xato.")
		return
	}
	var b strings.Builder
	b.WriteString("🧾 CHEK TAHLILI\n\n")
	if len(items) == 0 {
		b.WriteString("Mahsulotlar aniq ajratilmadi.\n")
	} else {
		b.WriteString("🛒 Mahsulotlar:\n")
		for i, item := range items {
			fmt.Fprintf(&b, "%d. %s — %s so‘m\n", i+1, item.Name, formatMoney(item.Price))
		}
	}
	fmt.Fprintf(&b, "\n💰 Aniqlangan jami: %s so‘m\n\n", formatMoney(total))
	b.WriteString("Diqqat: OCR xato qilishi mumkin. Chekdagi jami summani tekshiring.")
	keyboard := tgbotapi.NewInlineKeyboardMarkup(tgbotapi.NewInlineKeyboardRow(
		tgbotapi.NewInlineKeyboardButtonData("✅ Tasdiqlash", fmt.Sprintf("rc:ok:%d", id)),
		tgbotapi.NewInlineKeyboardButtonData("❌ Bekor qilish", fmt.Sprintf("rc:no:%d", id)),
	))
	msg := tgbotapi.NewMessage(chatID, b.String())
	msg.ReplyMarkup = keyboard
	if _, err := bot.Send(msg); err != nil {
		log.Printf("Tahlil natijasi yuborilmadi: %v", err)
	}
}

func createPending(userID, total int64, items []ReceiptItem, raw string) (int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO pending_receipts(user_id,total,raw_text,created_at) VALUES(?,?,?,?)`, userID, total, raw, time.Now().UTC().Format("2006-01-02 15:04:05"))
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	for _, item := range items {
		if strings.TrimSpace(item.Name) == "" || item.Price < 0 {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO pending_items(pending_id,name,price) VALUES(?,?,?)`, id, item.Name, item.Price); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

func handleCallback(c *tgbotapi.CallbackQuery) {
	if c == nil {
		return
	}
	parts := strings.Split(c.Data, ":")
	if len(parts) != 3 || parts[0] != "rc" {
		_, _ = bot.Request(tgbotapi.NewCallback(c.ID, "Noma’lum amal"))
		return
	}
	id, err := strconvParseID(parts[2])
	if err != nil {
		_, _ = bot.Request(tgbotapi.NewCallback(c.ID, "Chek identifikatori noto‘g‘ri"))
		return
	}
	_, _ = bot.Request(tgbotapi.NewCallback(c.ID, "Qabul qilindi"))
	if c.Message == nil {
		return
	}
	switch parts[1] {
	case "ok":
		err := confirmPending(c.From.ID, id)
		if errors.Is(err, sql.ErrNoRows) {
			sendMessage(c.Message.Chat.ID, "⚠️ Bu chek topilmadi yoki u sizga tegishli emas.")
			return
		}
		if err != nil {
			log.Printf("Chek tasdiqlash xatosi: %v", err)
			sendMessage(c.Message.Chat.ID, "❌ Chekni saqlashda xato. Qayta urinib ko‘ring.")
			return
		}
		sendMessage(c.Message.Chat.ID, "✅ Chek muvaffaqiyatli saqlandi!")
	case "no":
		res, err := db.Exec(`DELETE FROM pending_receipts WHERE id=? AND user_id=?`, id, c.From.ID)
		if err != nil {
			sendMessage(c.Message.Chat.ID, "❌ Chekni bekor qilishda xato.")
			return
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			sendMessage(c.Message.Chat.ID, "⚠️ Bekor qilinadigan chek topilmadi.")
		} else {
			sendMessage(c.Message.Chat.ID, "🗑 Chek bekor qilindi. Ma’lumotlar saqlanmadi.")
		}
	default:
		sendMessage(c.Message.Chat.ID, "Noma’lum amal.")
	}
	if c.Message != nil {
		edit := tgbotapi.NewEditMessageReplyMarkup(c.Message.Chat.ID, c.Message.MessageID, tgbotapi.InlineKeyboardMarkup{InlineKeyboard: [][]tgbotapi.InlineKeyboardButton{}})
		_, _ = bot.Request(edit)
	}
}

func confirmPending(userID, id int64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var total int64
	var raw string
	err = tx.QueryRow(`SELECT total,raw_text FROM pending_receipts WHERE id=? AND user_id=?`, id, userID).Scan(&total, &raw)
	if err != nil {
		return err
	}
	res, err := tx.Exec(`INSERT INTO receipts(user_id,total,raw_text,created_at) VALUES(?,?,?,?)`, userID, total, raw, time.Now().UTC().Format("2006-01-02 15:04:05"))
	if err != nil {
		return err
	}
	receiptID, err := res.LastInsertId()
	if err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT name,price FROM pending_items WHERE pending_id=?`, id)
	if err != nil {
		return err
	}
	var items []ReceiptItem
	for rows.Next() {
		var item ReceiptItem
		if err := rows.Scan(&item.Name, &item.Price); err != nil {
			rows.Close()
			return err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, item := range items {
		if _, err := tx.Exec(`INSERT INTO receipt_items(receipt_id,name,price) VALUES(?,?,?)`, receiptID, item.Name, item.Price); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM pending_receipts WHERE id=? AND user_id=?`, id, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func saveReceipt(userID, total int64, items []ReceiptItem) error {
	id, err := createPending(userID, total, items, "")
	if err != nil {
		return err
	}
	return confirmPending(userID, id)
}

func showStatistics(userID, chatID int64) {
	now := time.Now().In(tashkent)
	startToday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, tashkent)
	weekday := int(startToday.Weekday())
	if weekday == 0 {
		weekday = 7
	}
	startWeek := startToday.AddDate(0, 0, -(weekday - 1))
	startMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, tashkent)
	today, err := getTotalSince(userID, startToday)
	if err != nil {
		log.Println(err)
		sendMessage(chatID, "Statistikani olishda xato.")
		return
	}
	week, err := getTotalSince(userID, startWeek)
	if err != nil {
		log.Println(err)
		sendMessage(chatID, "Statistikani olishda xato.")
		return
	}
	month, err := getTotalSince(userID, startMonth)
	if err != nil {
		log.Println(err)
		sendMessage(chatID, "Statistikani olishda xato.")
		return
	}
	sendMessage(chatID, "📊 XARAJATLARINGIZ\n\n📅 Bugun: "+formatMoney(today)+" so‘m\n🗓 Shu haftada: "+formatMoney(week)+" so‘m\n📆 Shu oyda: "+formatMoney(month)+" so‘m")
}

func getTotalSince(userID int64, start time.Time) (int64, error) {
	var total int64
	err := db.QueryRow(`SELECT COALESCE(SUM(total),0) FROM receipts WHERE user_id=? AND created_at>=?`, userID, start.UTC().Format("2006-01-02 15:04:05")).Scan(&total)
	return total, err
}

func showHistory(userID, chatID int64) {
	rows, err := db.Query(`SELECT id,total,created_at FROM receipts WHERE user_id=? ORDER BY created_at DESC,id DESC LIMIT 10`, userID)
	if err != nil {
		log.Println(err)
		sendMessage(chatID, "Tarixni olishda xato.")
		return
	}
	defer rows.Close()
	var b strings.Builder
	b.WriteString("🧾 OXIRGI CHEKLAR\n\n")
	count := 0
	for rows.Next() {
		var id, total int64
		var created string
		if err := rows.Scan(&id, &total, &created); err != nil {
			log.Println(err)
			continue
		}
		count++
		t, err := time.ParseInLocation("2006-01-02 15:04:05", created, time.UTC)
		timeText := created
		if err == nil {
			timeText = t.In(tashkent).Format("02.01.2006 15:04")
		}
		fmt.Fprintf(&b, "%d. Chek #%d\n💰 %s so‘m\n🕒 %s\n\n", count, id, formatMoney(total), timeText)
	}
	if err := rows.Err(); err != nil {
		log.Println(err)
		sendMessage(chatID, "Tarixni o‘qishda xato.")
		return
	}
	if count == 0 {
		sendMessage(chatID, "Hozircha saqlangan cheklar yo‘q. 📭")
		return
	}
	sendMessage(chatID, b.String())
}

func formatMoney(value int64) string {
	raw := strconv.FormatInt(value, 10)
	if strings.HasPrefix(raw, "-") {
		return "-" + groupDigits(raw[1:])
	}
	return groupDigits(raw)
}
func groupDigits(raw string) string {
	if len(raw) <= 3 {
		return raw
	}
	var b strings.Builder
	for i, r := range raw {
		if i > 0 && (len(raw)-i)%3 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}
func truncateText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "\n...[qisqartirildi]"
}
func strconvParseID(s string) (int64, error) {
	var id int64
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("invalid id")
		}
		id = id*10 + int64(r-'0')
		if id > 1<<62 {
			return 0, fmt.Errorf("id too large")
		}
	}
	if id <= 0 {
		return 0, fmt.Errorf("invalid id")
	}
	return id, nil
}
