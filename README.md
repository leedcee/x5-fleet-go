# Учёт автопарка

Сервис импортирует шесть CSV, выдаёт карточки и списки, строит пять отчётов в JSON и CSV. Все принятые записи хранятся в PostgreSQL. При запуске сервис создаёт недостающие таблицы.

## Запуск через Docker Compose

В корне проекта выполните

    docker compose up -d --build
    docker compose ps

После запуска откройте http://localhost:8000/health. На пустой базе все шесть счётчиков равны нулю. Первой сборке нужен доступ к образам и модулям Go.

Для проверки сохранности данных выполните после импорта

    docker compose restart app

Дождитесь ответа /health и сравните счётчики и /reports/violations. База использует том db-data. Том app-data доступен по DATA_DIR, хранить в нём копии CSV не требуется. Команда docker compose down останавливает сервисы, сохраняя тома. Флаг -v удаляет тома вместе с данными.

## Запуск без Docker

Нужны Go 1.25 или новее и доступная база PostgreSQL. Укажите строку подключения в DATABASE_URL через окружение. Пользователю базы нужны права на создание таблиц. PORT по умолчанию равен 8000.

    go build ./cmd/server
    ./server

В Windows вторая команда — .\server.exe. Для разработки также подходит go run ./cmd/server.

## Тесты

В отдельной базе PostgreSQL задайте DATABASE_URL для тестового процесса. В PowerShell можно запросить строку подключения без записи её в историю команд.

    $env:DATABASE_URL = Read-Host "URL тестовой базы PostgreSQL"
    go test ./...

Для повторного запуска без кэша используйте go test -count=1 ./... . Тесты создают схему и используют временную таблицу для синтетических записей. Проверяются импорт, повторная загрузка, ошибки параметров и CSV, отсутствие норм, отчёты и повторная инициализация сервиса.

## Импорт и отчёты

Подставьте путь к файлу в команду и повторите её для vehicles, drivers, waybills, fuel_norms, fuel_records и maintenance, меняя имя файла и последний сегмент URL.

    curl -F "file=@vehicles.csv" http://localhost:8000/import/vehicles

В Windows PowerShell используйте curl.exe. Примеры запросов

    curl "http://localhost:8000/reports/fuel?year=2025&month=1"
    curl "http://localhost:8000/reports/maintenance-due?as_of=2025-01-31"
    curl "http://localhost:8000/reports/violations?format=csv" -o violations.csv
    curl "http://localhost:8000/reports/utilization?year=2025&month=1"
    curl "http://localhost:8000/reports/drivers?year=2025&month=1"

Без коэффициента для выезда топливный отчёт и полный отчёт о нарушениях вернут 422. После импорта норм повторите запрос.
