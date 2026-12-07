# Chekk Uz — Telegram chek tahlil bot

## Talablar
- Go 1.23+
- Tesseract OCR
- Tesseract til paketlaridan kamida bittasi: `eng`, `rus` yoki `uzb`

## Ishga tushirish
1. `.env.example` faylidan `.env` yarating.
2. `.env` ichidagi `BOT_TOKEN` qiymatini BotFather tokeni bilan to‘ldiring.
3. Terminalda loyiha papkasida:

```bash
go mod tidy
go test ./...
go run .
```

SQLite bazasi `receipts.db` faylida avtomatik yaratiladi.

## Tesseract tekshirish

```bash
tesseract --version
tesseract --list-langs
```

Bot mavjud bo‘lgan `uzb`, `rus`, `eng` tillarini ishlatadi. Til paketi bo‘lmasa, OCR ishlamaydi.

## Muhim
OCR natijasi doim ham aniq bo‘lmaydi. Bot summani topolmasa chekni saqlamaydi. Saqlashdan oldin foydalanuvchi natijani tasdiqlashi shart. Mahsulot narxlarini avtomatik ajratish evristik usulda; har bir chek formatida to‘g‘ri chiqishi kafolatlanmaydi.
