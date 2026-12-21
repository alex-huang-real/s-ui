#!/bin/bash

red='\033[0;31m'
green='\033[0;32m'
yellow='\033[0;33m'
plain='\033[0m'

readonly SUI_RELEASE_REPOSITORY='alex-huang-real/s-ui'
readonly SUI_RELEASE_TAG_PATTERN='^v[0-9]+\.[0-9]+\.[0-9]+-[A-Za-z0-9]+(-[A-Za-z0-9]+)*\.[1-9][0-9]*$'

# Stamped only in the install.sh asset of a tagged GitHub release.
readonly bundled_release=''
if [[ $# == 2 && $1 == --role && -n $bundled_release ]]; then set -- "$bundled_release" "$@"; fi
# Default to installing both controller and local agent on systemd hosts.
role=all
case $# in
    1) release_tag=$1 ;;
    3)
        if [[ $1 == --role ]]; then role=$2; release_tag=$3
        elif [[ $2 == --role ]]; then role=$3; release_tag=$1
        else exit 2; fi ;;
    *) echo "Usage: install.sh TAG [--role controller|agent|all]" >&2; exit 2 ;;
esac
case $role in controller|agent|all) ;; *) echo "Unknown role: $role" >&2; exit 2 ;; esac
if ! [[ "$release_tag" =~ $SUI_RELEASE_TAG_PATTERN ]]; then
    printf 'Pass a published custom release tag from %s, for example v1.6.10-multi-node.1.\n' "$SUI_RELEASE_REPOSITORY" >&2
    exit 1
fi

cur_dir=$(pwd)

#############################################
# Localization
#
# The installer speaks the six languages of the panel UI:
#   en (default), fa, ru, vi, zhcn, zhtw
# Pick one with the SUI_LANG environment variable, e.g.
#   SUI_LANG=fa bash install.sh v1.6.10-multi-node.1
# When SUI_LANG is unset the system $LANG is used as a hint.
#
# Messages are stored in flat variables (MSG_<lang>_<key>) and read through
# indirect expansion so the script also works on the older bash 3.2.
#############################################

detect_lang() {
    local l="${SUI_LANG:-}"
    if [[ -z "$l" ]]; then
        case "${LANG:-}" in
        fa*) l=fa ;;
        ru*) l=ru ;;
        vi*) l=vi ;;
        zh_TW* | zh_HK* | zh-TW*) l=zhtw ;;
        zh*) l=zhcn ;;
        *) l=en ;;
        esac
    fi
    case "$l" in
    fa | ru | vi | zhcn | zhtw | en) ;;
    zh-cn | zh_cn | zhCN) l=zhcn ;;
    zh-tw | zh_tw | zhTW) l=zhtw ;;
    *) l=en ;;
    esac
    echo "$l"
}
lang=$(detect_lang)

# d <lang> <key> <text> — define a localized message.
d() { eval "MSG_${1}_${2}=\$3"; }

d en root_err "Please run this script with root privilege"
d en os_fail "Failed to check the system OS, please contact the author!"
d en os_release "The OS release is:"
d en unsupported_arch "Unsupported CPU architecture!"
d en installing_base "Installing required packages..."
d en migrating "Migration..."
d en finished_modify "Install/update finished! For security it's recommended to modify panel settings"
d en ask_modify "Do you want to continue with the modification [y/n]? "
d en enter_port "Enter the panel port (leave blank for existing/default value):"
d en enter_path "Enter the panel path (leave blank for existing/default value):"
d en enter_subport "Enter the subscription port (leave blank for existing/default value):"
d en enter_subpath "Enter the subscription path (leave blank for existing/default value):"
d en initializing "Initializing, please wait..."
d en ask_admin "Do you want to change admin credentials [y/n]? "
d en set_user "Please set up your username: "
d en set_pass "Please set up your password: "
d en checksum_ok "Checksum verified."
d en checksum_fail "Checksum does NOT match. The download may be corrupt or tampered with. Aborting."
d en no_checksums "No SHA256SUMS published for this release; skipping checksum verification."
d en checksum_unusable "SHA256SUMS could not be used to verify the download (missing entry, empty file or no sha256sum). Aborting."
d en sums_fetch_fail "Failed to download SHA256SUMS for this release. Aborting."
d en creds_empty "Username and password can not be empty."
d en creds_failed "Failed to set the admin credentials."
d en current_creds "Your current admin credentials:"
d en cancelled "cancel..."
d en fresh_random "this is a fresh installation, will generate random login info for security concerns:"
d en forgot_info "if you forgot your login info, you can type s-ui for configuration menu"
d en upgrade_keep "this is your upgrade, will keep old settings. If you forgot your login info, you can type s-ui for configuration menu"
d en stopping_singbox "Stopping sing-box service..."
d en bin_exists "directory exists yet! Please check the content and delete it manually after migration"
d en got_version "Got s-ui latest version: %s, beginning the installation..."
d en fetch_fail "Failed to fetch s-ui version, it maybe due to Github API restrictions, please try it later"
d en download_fail "Downloading s-ui failed, please be sure that your server can access Github"
d en begin_install "Beginning the install s-ui v%s"
d en download_ver_fail "download s-ui v%s failed, please check the version exists"
d en extract_fail "Extracting s-ui failed, the archive may be corrupt or the disk is full"
d en broken_bin "The installed s-ui binary does not run, the installation is incomplete"
d en install_finished "installation finished, it is up and running now..."
d en access_panel "You may access the Panel with following URL(s):"
d en executing "Executing..."

d fa root_err "لطفاً این اسکریپت را با دسترسی root اجرا کنید"
d fa os_fail "تشخیص سیستم عامل ناموفق بود، لطفاً با سازنده تماس بگیرید!"
d fa os_release "نسخهٔ سیستم عامل:"
d fa unsupported_arch "معماری پردازنده پشتیبانی نمی شود!"
d fa installing_base "در حال نصب پکیج های موردنیاز..."
d fa migrating "در حال مهاجرت پایگاه داده..."
d fa finished_modify "نصب/به روزرسانی به پایان رسید! برای امنیت بهتر است تنظیمات پنل را تغییر دهید"
d fa ask_modify "آیا می خواهید تنظیمات را تغییر دهید [y/n]؟ "
d fa enter_port "پورت پنل را وارد کنید (برای مقدار فعلی/پیش فرض خالی بگذارید):"
d fa enter_path "مسیر پنل را وارد کنید (برای مقدار فعلی/پیش فرض خالی بگذارید):"
d fa enter_subport "پورت اشتراک (subscription) را وارد کنید (برای مقدار فعلی/پیش فرض خالی بگذارید):"
d fa enter_subpath "مسیر اشتراک (subscription) را وارد کنید (برای مقدار فعلی/پیش فرض خالی بگذارید):"
d fa initializing "در حال آماده سازی، لطفاً صبر کنید..."
d fa ask_admin "آیا می خواهید نام کاربری و رمز ادمین را تغییر دهید [y/n]؟ "
d fa set_user "نام کاربری خود را وارد کنید: "
d fa set_pass "رمز عبور خود را وارد کنید: "
d fa checksum_ok "صحت فایل تایید شد."
d fa checksum_fail "مقدار checksum مطابقت ندارد. فایل دانلودشده خراب یا دستکاری شده است. عملیات متوقف شد."
d fa no_checksums "برای این نسخه فایل SHA256SUMS منتشر نشده؛ بررسی checksum انجام نشد."
d fa checksum_unusable "امکان بررسی فایل دانلودشده با SHA256SUMS نبود (ورودی ناموجود، فایل خالی یا نبودن sha256sum). عملیات متوقف شد."
d fa sums_fetch_fail "دانلود فایل SHA256SUMS این نسخه ناموفق بود. عملیات متوقف شد."
d fa creds_empty "نام کاربری و رمز عبور نمی‌توانند خالی باشند."
d fa creds_failed "تنظیم نام کاربری و رمز ادمین ناموفق بود."
d fa current_creds "اطلاعات ورود ادمین فعلی شما:"
d fa cancelled "لغو شد..."
d fa fresh_random "این یک نصب تازه است؛ برای امنیت، اطلاعات ورود تصادفی ساخته می شود:"
d fa forgot_info "اگر اطلاعات ورود را فراموش کردید، دستور s-ui را برای منوی تنظیمات اجرا کنید"
d fa upgrade_keep "این یک ارتقا است و تنظیمات قبلی حفظ می شود. اگر اطلاعات ورود را فراموش کردید، دستور s-ui را برای منوی تنظیمات اجرا کنید"
d fa stopping_singbox "در حال متوقف کردن سرویس sing-box..."
d fa bin_exists "پوشه هنوز وجود دارد! لطفاً محتوای آن را بررسی و پس از مهاجرت به صورت دستی حذف کنید"
d fa got_version "آخرین نسخهٔ s-ui دریافت شد: %s، شروع نصب..."
d fa fetch_fail "دریافت نسخهٔ s-ui ناموفق بود؛ ممکن است به دلیل محدودیت های Github API باشد، بعداً دوباره تلاش کنید"
d fa download_fail "دانلود s-ui ناموفق بود؛ مطمئن شوید سرور شما به Github دسترسی دارد"
d fa begin_install "شروع نصب s-ui نسخهٔ v%s"
d fa download_ver_fail "دانلود s-ui نسخهٔ v%s ناموفق بود؛ لطفاً از وجود این نسخه مطمئن شوید"
d fa extract_fail "استخراج s-ui ناموفق بود؛ ممکن است فایل خراب باشد یا فضای دیسک پر باشد"
d fa broken_bin "باینری نصب‌شدهٔ s-ui اجرا نمی‌شود؛ نصب ناقص است"
d fa install_finished "نصب به پایان رسید و هم اکنون در حال اجراست..."
d fa access_panel "می توانید از طریق آدرس (های) زیر به پنل دسترسی داشته باشید:"
d fa executing "در حال اجرا..."

d ru root_err "Пожалуйста, запустите этот скрипт с правами root"
d ru os_fail "Не удалось определить ОС, пожалуйста, свяжитесь с автором!"
d ru os_release "Версия ОС:"
d ru unsupported_arch "Неподдерживаемая архитектура процессора!"
d ru installing_base "Установка необходимых пакетов..."
d ru migrating "Миграция..."
d ru finished_modify "Установка/обновление завершено! В целях безопасности рекомендуется изменить настройки панели"
d ru ask_modify "Хотите изменить настройки [y/n]? "
d ru enter_port "Введите порт панели (оставьте пустым для текущего/значения по умолчанию):"
d ru enter_path "Введите путь панели (оставьте пустым для текущего/значения по умолчанию):"
d ru enter_subport "Введите порт подписки (оставьте пустым для текущего/значения по умолчанию):"
d ru enter_subpath "Введите путь подписки (оставьте пустым для текущего/значения по умолчанию):"
d ru initializing "Инициализация, пожалуйста, подождите..."
d ru ask_admin "Хотите изменить учётные данные администратора [y/n]? "
d ru set_user "Задайте имя пользователя: "
d ru set_pass "Задайте пароль: "
d ru checksum_ok "Контрольная сумма проверена."
d ru checksum_fail "Контрольная сумма не совпадает. Файл повреждён или подменён. Прерывание."
d ru no_checksums "Для этого релиза нет SHA256SUMS; проверка контрольной суммы пропущена."
d ru checksum_unusable "Не удалось проверить загрузку по SHA256SUMS (нет записи, пустой файл или нет sha256sum). Прерывание."
d ru sums_fetch_fail "Не удалось загрузить SHA256SUMS для этого релиза. Прерывание."
d ru creds_empty "Имя пользователя и пароль не могут быть пустыми."
d ru creds_failed "Не удалось задать учётные данные администратора."
d ru current_creds "Ваши текущие учётные данные администратора:"
d ru cancelled "отмена..."
d ru fresh_random "это новая установка, в целях безопасности будут сгенерированы случайные данные для входа:"
d ru forgot_info "если вы забыли данные для входа, введите s-ui для меню настроек"
d ru upgrade_keep "это обновление, старые настройки сохранятся. Если вы забыли данные для входа, введите s-ui для меню настроек"
d ru stopping_singbox "Остановка службы sing-box..."
d ru bin_exists "каталог всё ещё существует! Проверьте содержимое и удалите его вручную после миграции"
d ru got_version "Получена последняя версия s-ui: %s, начинается установка..."
d ru fetch_fail "Не удалось получить версию s-ui, возможно из-за ограничений Github API, попробуйте позже"
d ru download_fail "Не удалось загрузить s-ui, убедитесь, что ваш сервер имеет доступ к Github"
d ru begin_install "Начинается установка s-ui v%s"
d ru download_ver_fail "загрузка s-ui v%s не удалась, проверьте существование этой версии"
d ru extract_fail "Не удалось распаковать s-ui: архив повреждён или на диске нет места"
d ru broken_bin "Установленный файл s-ui не запускается, установка неполная"
d ru install_finished "установка завершена, панель запущена и работает..."
d ru access_panel "Вы можете получить доступ к панели по следующим URL:"
d ru executing "Выполнение..."

d vi root_err "Vui lòng chạy tập lệnh này với quyền root"
d vi os_fail "Không thể xác định hệ điều hành, vui lòng liên hệ tác giả!"
d vi os_release "Phiên bản hệ điều hành:"
d vi unsupported_arch "Kiến trúc CPU không được hỗ trợ!"
d vi installing_base "Đang cài đặt các gói cần thiết..."
d vi migrating "Đang di trú..."
d vi finished_modify "Cài đặt/cập nhật hoàn tất! Vì bảo mật, bạn nên chỉnh sửa cài đặt bảng điều khiển"
d vi ask_modify "Bạn có muốn tiếp tục chỉnh sửa [y/n]? "
d vi enter_port "Nhập cổng bảng điều khiển (để trống để giữ giá trị hiện tại/mặc định):"
d vi enter_path "Nhập đường dẫn bảng điều khiển (để trống để giữ giá trị hiện tại/mặc định):"
d vi enter_subport "Nhập cổng subscription (để trống để giữ giá trị hiện tại/mặc định):"
d vi enter_subpath "Nhập đường dẫn subscription (để trống để giữ giá trị hiện tại/mặc định):"
d vi initializing "Đang khởi tạo, vui lòng đợi..."
d vi ask_admin "Bạn có muốn thay đổi thông tin đăng nhập quản trị [y/n]? "
d vi set_user "Vui lòng đặt tên người dùng: "
d vi set_pass "Vui lòng đặt mật khẩu: "
d vi checksum_ok "Đã xác minh checksum."
d vi checksum_fail "Checksum KHÔNG khớp. Tệp tải về có thể bị hỏng hoặc bị can thiệp. Đang hủy."
d vi no_checksums "Bản phát hành này không có SHA256SUMS; bỏ qua xác minh checksum."
d vi checksum_unusable "Không thể dùng SHA256SUMS để xác minh tệp tải về (thiếu mục, tệp rỗng hoặc không có sha256sum). Đang hủy."
d vi sums_fetch_fail "Không tải được SHA256SUMS của bản phát hành này. Đang hủy."
d vi creds_empty "Tên đăng nhập và mật khẩu không được để trống."
d vi creds_failed "Không thể đặt thông tin đăng nhập quản trị."
d vi current_creds "Thông tin đăng nhập quản trị hiện tại của bạn:"
d vi cancelled "đã hủy..."
d vi fresh_random "đây là cài đặt mới, sẽ tạo thông tin đăng nhập ngẫu nhiên vì lý do bảo mật:"
d vi forgot_info "nếu bạn quên thông tin đăng nhập, hãy gõ s-ui để mở menu cấu hình"
d vi upgrade_keep "đây là bản nâng cấp, cài đặt cũ sẽ được giữ lại. Nếu quên thông tin đăng nhập, hãy gõ s-ui để mở menu cấu hình"
d vi stopping_singbox "Đang dừng dịch vụ sing-box..."
d vi bin_exists "thư mục vẫn tồn tại! Vui lòng kiểm tra nội dung và xóa thủ công sau khi di trú"
d vi got_version "Đã lấy phiên bản s-ui mới nhất: %s, bắt đầu cài đặt..."
d vi fetch_fail "Không thể lấy phiên bản s-ui, có thể do giới hạn của Github API, vui lòng thử lại sau"
d vi download_fail "Tải s-ui thất bại, hãy chắc chắn máy chủ của bạn có thể truy cập Github"
d vi begin_install "Bắt đầu cài đặt s-ui v%s"
d vi download_ver_fail "tải s-ui v%s thất bại, vui lòng kiểm tra phiên bản có tồn tại không"
d vi extract_fail "Giải nén s-ui thất bại, tệp có thể bị hỏng hoặc đĩa đã đầy"
d vi broken_bin "Tệp s-ui đã cài đặt không chạy được, quá trình cài đặt chưa hoàn tất"
d vi install_finished "cài đặt hoàn tất, hiện đang chạy..."
d vi access_panel "Bạn có thể truy cập bảng điều khiển qua (các) URL sau:"
d vi executing "Đang thực thi..."

d zhcn root_err "请使用 root 权限运行此脚本"
d zhcn os_fail "无法检测系统操作系统，请联系作者！"
d zhcn os_release "操作系统版本："
d zhcn unsupported_arch "不支持的 CPU 架构！"
d zhcn installing_base "正在安装所需软件包..."
d zhcn migrating "正在迁移..."
d zhcn finished_modify "安装/更新完成！为了安全，建议修改面板设置"
d zhcn ask_modify "是否继续修改设置 [y/n]？ "
d zhcn enter_port "请输入面板端口（留空则使用现有/默认值）："
d zhcn enter_path "请输入面板路径（留空则使用现有/默认值）："
d zhcn enter_subport "请输入订阅端口（留空则使用现有/默认值）："
d zhcn enter_subpath "请输入订阅路径（留空则使用现有/默认值）："
d zhcn initializing "正在初始化，请稍候..."
d zhcn ask_admin "是否修改管理员账号密码 [y/n]？ "
d zhcn set_user "请设置您的用户名： "
d zhcn set_pass "请设置您的密码： "
d zhcn checksum_ok "校验和已验证。"
d zhcn checksum_fail "校验和不匹配，下载文件可能已损坏或被篡改。已中止。"
d zhcn no_checksums "此版本未发布 SHA256SUMS，已跳过校验和验证。"
d zhcn checksum_unusable "无法使用 SHA256SUMS 验证下载文件（缺少条目、文件为空或缺少 sha256sum）。已中止。"
d zhcn sums_fetch_fail "下载此版本的 SHA256SUMS 失败。已中止。"
d zhcn creds_empty "用户名和密码不能为空。"
d zhcn creds_failed "设置管理员账号密码失败。"
d zhcn current_creds "您当前的管理员登录信息："
d zhcn cancelled "已取消..."
d zhcn fresh_random "这是全新安装，为了安全将生成随机登录信息："
d zhcn forgot_info "如果忘记登录信息，可以输入 s-ui 打开配置菜单"
d zhcn upgrade_keep "这是升级，将保留旧设置。如果忘记登录信息，可以输入 s-ui 打开配置菜单"
d zhcn stopping_singbox "正在停止 sing-box 服务..."
d zhcn bin_exists "目录仍然存在！请检查内容并在迁移后手动删除"
d zhcn got_version "已获取 s-ui 最新版本：%s，开始安装..."
d zhcn fetch_fail "获取 s-ui 版本失败，可能是由于 Github API 限制，请稍后再试"
d zhcn download_fail "下载 s-ui 失败，请确保您的服务器可以访问 Github"
d zhcn begin_install "开始安装 s-ui v%s"
d zhcn download_ver_fail "下载 s-ui v%s 失败，请检查该版本是否存在"
d zhcn extract_fail "解压 s-ui 失败，压缩包可能已损坏或磁盘空间不足"
d zhcn broken_bin "已安装的 s-ui 程序无法运行，安装不完整"
d zhcn install_finished "安装完成，现已运行..."
d zhcn access_panel "您可以通过以下 URL 访问面板："
d zhcn executing "正在执行..."

d zhtw root_err "請使用 root 權限執行此腳本"
d zhtw os_fail "無法偵測系統作業系統，請聯絡作者！"
d zhtw os_release "作業系統版本："
d zhtw unsupported_arch "不支援的 CPU 架構！"
d zhtw installing_base "正在安裝所需套件..."
d zhtw migrating "正在遷移..."
d zhtw finished_modify "安裝/更新完成！為了安全，建議修改面板設定"
d zhtw ask_modify "是否繼續修改設定 [y/n]？ "
d zhtw enter_port "請輸入面板連接埠（留空則使用現有/預設值）："
d zhtw enter_path "請輸入面板路徑（留空則使用現有/預設值）："
d zhtw enter_subport "請輸入訂閱連接埠（留空則使用現有/預設值）："
d zhtw enter_subpath "請輸入訂閱路徑（留空則使用現有/預設值）："
d zhtw initializing "正在初始化，請稍候..."
d zhtw ask_admin "是否修改管理員帳號密碼 [y/n]？ "
d zhtw set_user "請設定您的使用者名稱： "
d zhtw set_pass "請設定您的密碼： "
d zhtw checksum_ok "校驗和已驗證。"
d zhtw checksum_fail "校驗和不相符，下載檔案可能已損毀或被竄改。已中止。"
d zhtw no_checksums "此版本未發布 SHA256SUMS，已略過校驗和驗證。"
d zhtw checksum_unusable "無法使用 SHA256SUMS 驗證下載檔案（缺少項目、檔案為空或缺少 sha256sum）。已中止。"
d zhtw sums_fetch_fail "下載此版本的 SHA256SUMS 失敗。已中止。"
d zhtw creds_empty "使用者名稱與密碼不能為空。"
d zhtw creds_failed "設定管理員帳號密碼失敗。"
d zhtw current_creds "您目前的管理員登入資訊："
d zhtw cancelled "已取消..."
d zhtw fresh_random "這是全新安裝，為了安全將產生隨機登入資訊："
d zhtw forgot_info "如果忘記登入資訊，可以輸入 s-ui 開啟設定選單"
d zhtw upgrade_keep "這是升級，將保留舊設定。如果忘記登入資訊，可以輸入 s-ui 開啟設定選單"
d zhtw stopping_singbox "正在停止 sing-box 服務..."
d zhtw bin_exists "目錄仍然存在！請檢查內容並在遷移後手動刪除"
d zhtw got_version "已取得 s-ui 最新版本：%s，開始安裝..."
d zhtw fetch_fail "取得 s-ui 版本失敗，可能是由於 Github API 限制，請稍後再試"
d zhtw download_fail "下載 s-ui 失敗，請確保您的伺服器可以存取 Github"
d zhtw begin_install "開始安裝 s-ui v%s"
d zhtw download_ver_fail "下載 s-ui v%s 失敗，請檢查該版本是否存在"
d zhtw extract_fail "解壓 s-ui 失敗，壓縮檔可能已損毀或磁碟空間不足"
d zhtw broken_bin "已安裝的 s-ui 程式無法執行，安裝不完整"
d zhtw install_finished "安裝完成，現已執行..."
d zhtw access_panel "您可以透過以下 URL 存取面板："
d zhtw executing "正在執行..."

# t <key> — return the localized message, falling back to English.
t() {
    local var="MSG_${lang}_$1"
    local val="${!var}"
    if [[ -z "$val" ]]; then
        var="MSG_en_$1"
        val="${!var}"
    fi
    printf '%s' "$val"
}

# check root
[[ $EUID -ne 0 ]] && echo -e "${red}$(t root_err)${plain}\n" && exit 1

# Check OS and set release variable
if [[ -f /etc/os-release ]]; then
    source /etc/os-release
    release=$ID
elif [[ -f /usr/lib/os-release ]]; then
    source /usr/lib/os-release
    release=$ID
else
    echo -e "${red}$(t os_fail)${plain}" >&2
    exit 1
fi
echo -e "$(t os_release) $release"

# Detect the init system (systemd vs OpenRC used by Alpine)
if [[ "$release" == "alpine" ]]; then
    init_system="openrc"
elif command -v systemctl >/dev/null 2>&1 && [[ -d /run/systemd/system ]]; then
    init_system="systemd"
elif command -v rc-service >/dev/null 2>&1; then
    init_system="openrc"
else
    init_system="systemd"
fi

arch() {
    case "$(uname -m)" in
    x86_64 | x64 | amd64) echo 'amd64' ;;
    i*86 | x86) echo '386' ;;
    armv8* | armv8 | arm64 | aarch64) echo 'arm64' ;;
    armv7* | armv7 | arm) echo 'armv7' ;;
    armv6* | armv6) echo 'armv6' ;;
    armv5* | armv5) echo 'armv5' ;;
    s390x) echo 's390x' ;;
    *) echo -e "${red}$(t unsupported_arch)${plain}" >&2; return 1 ;;
    esac
}

install_base() {
    echo -e "${yellow}$(t installing_base)${plain}"
    case "${release}" in
    centos | almalinux | rocky | oracle)
        yum -y update && yum install -y -q wget curl tar jq
        ;;
    fedora | rhel)
        dnf -y update && dnf install -y -q wget curl tar jq
        ;;
    arch | manjaro | parch)
        pacman -Syu && pacman -Syu --noconfirm wget curl tar jq
        ;;
    opensuse-tumbleweed)
        zypper refresh && zypper -q install -y wget curl tar jq
        ;;
    alpine)
        # Alpine uses apk and OpenRC; bash is needed for the s-ui menu script.
        apk update && apk add --no-cache wget curl tar jq bash openrc
        ;;
    *)
        apt-get update && apt-get install -y -q wget curl tar jq
        ;;
    esac
}

# Write OpenRC service definitions (Alpine and other OpenRC systems).
install_openrc_service() {
    local sock_env="" sock_post=""
    if [[ $role == all ]]; then
        sock_env='export SUI_AGENT_SOCKET=/run/s-ui/agent.sock'
        sock_post='start_post() {
    for i in 1 2 3 4 5 6 7 8 9 10; do
        if [ -S /run/s-ui/agent.sock ]; then
            chgrp s-ui-agent /run/s-ui /run/s-ui/agent.sock 2>/dev/null || true
            return 0
        fi
        sleep 0.2
    done
    return 0
}'
    fi
    cat >/etc/init.d/s-ui <<EOF
#!/sbin/openrc-run

description="s-ui Service"
export SUI_MODE=controller
${sock_env}
command="/usr/local/s-ui/sui"
command_background=true
directory="/usr/local/s-ui"
pidfile="/run/s-ui.pid"
output_log="/var/log/s-ui.log"
error_log="/var/log/s-ui.log"
respawn_delay=10
supervisor=supervise-daemon

depend() {
    need localmount
    use net dns logger firewall
    after net firewall
}

start_pre() {
    checkpath --directory --mode 0750 /run/s-ui
    chgrp s-ui-agent /run/s-ui 2>/dev/null || true
}

${sock_post}
EOF
    chmod +x /etc/init.d/s-ui
}

install_openrc_agent_service() {
    cat >/etc/init.d/s-ui-agent <<'EOF'
#!/sbin/openrc-run

description="s-ui sing-box agent"
if [ -f /etc/s-ui-agent/agent.env ]; then
    set -a
    . /etc/s-ui-agent/agent.env
    set +a
fi
command="/usr/local/bin/s-ui-agent"
command_args="${AGENT_ARGS:-}"
command_user="s-ui-agent:s-ui-agent"
command_background=true
directory="/var/lib/s-ui-agent"
pidfile="/run/s-ui-agent.pid"
output_log="/var/log/s-ui-agent.log"
error_log="/var/log/s-ui-agent.log"
respawn_delay=5
supervisor=supervise-daemon
rc_ulimit="-n 65536"

depend() {
    need localmount
    use net dns logger firewall
    after net firewall s-ui
}

start_pre() {
    checkpath --directory --owner s-ui-agent:s-ui-agent --mode 0700 /var/lib/s-ui-agent
}
EOF
    chmod +x /etc/init.d/s-ui-agent
}

config_after_install() {
    echo -e "${yellow}$(t migrating)${plain}"
    /usr/local/s-ui/sui migrate || return 1

    echo -e "${yellow}$(t finished_modify)${plain}"
    read -r -p "$(t ask_modify)" config_confirm
    if [[ "${config_confirm}" == "y" || "${config_confirm}" == "Y" ]]; then
        echo -e "${yellow}$(t enter_port)${plain}"
        read -r config_port
        echo -e "${yellow}$(t enter_path)${plain}"
        read -r config_path

        # Sub configuration
        echo -e "${yellow}$(t enter_subport)${plain}"
        read -r config_subPort
        echo -e "${yellow}$(t enter_subpath)${plain}"
        read -r config_subPath

        # Set configs
        echo -e "${yellow}$(t initializing)${plain}"
        params=()
        [ -z "$config_port" ] || params+=(-port "$config_port")
        [ -z "$config_path" ] || params+=(-path "$config_path")
        [ -z "$config_subPort" ] || params+=(-subPort "$config_subPort")
        [ -z "$config_subPath" ] || params+=(-subPath "$config_subPath")
        /usr/local/s-ui/sui setting "${params[@]}"

        read -r -p "$(t ask_admin)" admin_confirm
        if [[ "${admin_confirm}" == "y" || "${admin_confirm}" == "Y" ]]; then
            # First admin credentials. -s so the password does not end up on
            # screen or in the scrollback of a shared terminal.
            read -r -p "$(t set_user)" config_account
            read -r -s -p "$(t set_pass)" config_password
            echo

            # Both have to be non-empty. Passing an empty -password used to
            # store the hash of "", which authenticates anyone who submits an
            # empty password.
            if [[ -z "$config_account" || -z "$config_password" ]]; then
                echo -e "${red}$(t creds_empty)${plain}"
                exit 1
            fi

            # Set credentials
            echo -e "${yellow}$(t initializing)${plain}"
            if ! /usr/local/s-ui/sui admin -username "${config_account}" -password "${config_password}"; then
                echo -e "${red}$(t creds_failed)${plain}"
                exit 1
            fi
        else
            echo -e "${yellow}$(t current_creds)${plain}"
            /usr/local/s-ui/sui admin -show
        fi
    else
        echo -e "${red}$(t cancelled)${plain}"
        if [[ ! -f "/usr/local/s-ui/db/s-ui.db" ]]; then
            local usernameTemp=$(head -c 6 /dev/urandom | base64)
            local passwordTemp=$(head -c 18 /dev/urandom | base64)
            echo -e "$(t fresh_random)"
            echo -e "###############################################"
            echo -e "${green}username:${usernameTemp}${plain}"
            echo -e "${green}password:${passwordTemp}${plain}"
            echo -e "###############################################"
            echo -e "${red}$(t forgot_info)${plain}"
            if ! /usr/local/s-ui/sui admin -username "${usernameTemp}" -password "${passwordTemp}"; then
                echo -e "${red}$(t creds_failed)${plain}"
                exit 1
            fi
        else
            echo -e "${red}$(t upgrade_keep)${plain}"
        fi
    fi
}

prepare_services() {
    if [[ "${init_system}" == "systemd" ]]; then
        if [[ -f "/etc/systemd/system/sing-box.service" ]]; then
            echo -e "${yellow}$(t stopping_singbox)${plain}"
            systemctl stop sing-box
            rm -f /usr/local/s-ui/bin/sing-box /usr/local/s-ui/bin/runSingbox.sh /usr/local/s-ui/bin/signal
        fi
    fi
    if [[ -e "/usr/local/s-ui/bin" ]]; then
        echo -e "###############################################################"
        echo -e "${green}/usr/local/s-ui/bin${red} $(t bin_exists)${plain}"
        echo -e "###############################################################"
    fi
    if [[ "${init_system}" == "systemd" ]]; then
        systemctl daemon-reload
    fi
}

fetch() {
    local url=$1 result status next attempt
    for ((attempt=0; attempt<10; attempt++)); do
        case "$url" in
            "$1" | \
            https://release-assets.githubusercontent.com/* | https://objects.githubusercontent.com/* | \
            https://github-releases.githubusercontent.com/*) ;;
            *) printf 'Refusing release download outside %s.\n' "$SUI_RELEASE_REPOSITORY" >&2; return 1 ;;
        esac
        result=$(curl -q -fSg --proto '=https' --connect-timeout 10 --max-time 600 --progress-bar \
            -w '%{http_code} %{redirect_url}' -o "$2" "$url") || return 1
        read -r status next <<< "$result"
        case "$status" in
            200) return 0 ;;
            301|302|303|307|308) url=$next ;;
            *) return 1 ;;
        esac
    done
    return 1
}

# verify_checksum checks the downloaded archive against the SHA256SUMS file the
# release publishes. Every way of not being able to check -- an empty file, no
# entry for the archive, no sha256sum -- aborts like a mismatch does.
verify_checksum() {
    local archive="$1" sums="$2" name expected actual
    name=$(basename "$archive")

    if [[ ! -s "$sums" ]] || ! command -v sha256sum >/dev/null 2>&1; then
        echo -e "${red}$(t checksum_unusable)${plain}"
        return 1
    fi

    # Matched by filename, and the leading * that sha256sum writes for a binary
    # entry is accepted. Comparing the hashes directly rather than piping into
    # `sha256sum -c` keeps this independent of the working directory, which the
    # paths in a SHA256SUMS file are relative to.
    expected=$(awk -v f="$name" '$2 == f || $2 == "*" f { print $1; exit }' "$sums")
    if [[ -z "$expected" ]]; then
        echo -e "${red}$(t checksum_unusable)${plain}"
        return 1
    fi

    actual=$(sha256sum "$archive" | awk '{ print $1 }')
    if [[ "$expected" != "$actual" ]]; then
        echo -e "${red}$(t checksum_fail)${plain}"
        return 1
    fi
    echo -e "${green}$(t checksum_ok)${plain}"
}

# The old panel path stays self-contained so old tags without an agent still work.
stage_agent() {
    local name="s-ui-agent-linux-$arch_name.tar.gz" file version
    fetch "$base/$name" "$name" && verify_checksum "$name" "$sums" || return 1
    mkdir s-ui-agent || return 1
    for file in s-ui-agent s-ui.sh s-ui-agent.service agent.env.example; do
        tar -xOzf "$name" "s-ui-agent/$file" >"s-ui-agent/$file" || return 1
    done
    bash -n s-ui-agent/s-ui.sh &&
        grep -Fqx "readonly SUI_RELEASE_REPOSITORY='$SUI_RELEASE_REPOSITORY'" s-ui-agent/s-ui.sh &&
        chmod 755 s-ui-agent/s-ui-agent &&
        version=$(s-ui-agent/s-ui-agent -v) &&
        grep -q '^S-UI Agent' <<< "$version" &&
        awk -v tag="$tag" '$1=="S-UI" && $2=="Release" && $3==tag && NF==3 {ok=1} END {exit !ok}' <<< "$version"
}

install_atomic() {
    local tmp
    tmp=$(mktemp "$2.new.XXXXXXXX") || return 1
    if ! install -m "$3" "$1" "$tmp" || ! mv -fT "$tmp" "$2"; then
        rm -f -- "$tmp"
        return 1
    fi
}

service_stopped() {
    local name=$1 state
    if [[ $init_system == openrc ]]; then
        [[ -e /etc/init.d/$name ]] || return 0
        if rc-service "$name" status >/dev/null 2>&1; then
            echo "Drain the node and stop $name first." >&2
            return 1
        fi
        return 0
    fi
    state=$(systemctl show "$name.service" -p ActiveState --value) || return 1
    [[ $state == inactive || $state == failed ]] || {
        echo "Drain the node and stop $name.service before replacing it." >&2
        return 1
    }
}

agent_preflight() {
    local svc
    for svc in s-ui-agent s-ui-node-agent; do
        service_stopped "$svc" || return 1
    done
    [[ ! -L /usr/local/bin/s-ui-agent ]] || return 1
}

ensure_agent_user() {
    id s-ui-agent >/dev/null 2>&1 && return 0
    local shell
    shell=$(command -v nologin) || shell=/sbin/nologin
    if command -v useradd >/dev/null 2>&1; then
        useradd --system --user-group --home-dir /var/lib/s-ui-agent --shell "$shell" s-ui-agent || return 1
    elif command -v adduser >/dev/null 2>&1 && command -v addgroup >/dev/null 2>&1; then
        addgroup -S s-ui-agent || return 1
        adduser -S -D -H -h /var/lib/s-ui-agent -s "$shell" -G s-ui-agent s-ui-agent || return 1
    else
        echo "Neither useradd nor adduser found to create s-ui-agent user." >&2
        return 1
    fi
}

install_agent() {
    local bin=/usr/local/bin/s-ui-agent unit=/etc/systemd/system/s-ui-agent.service
    local old_bin=/usr/local/bin/s-ui-node-agent old_unit=/etc/systemd/system/s-ui-node-agent.service
    local old_enabled='' migrated=0
    agent_preflight || return 1
    ensure_agent_user || return 1
    mkdir -p /usr/local/bin /etc/s-ui-agent || return 1
    install_atomic s-ui-agent/agent.env.example /etc/s-ui-agent/agent.env.example 0644 || return 1
    if [[ $init_system == openrc ]]; then
        install -d -m 0700 -o s-ui-agent -g s-ui-agent /var/lib/s-ui-agent || return 1
        if [[ ! -e /etc/init.d/s-ui-agent && ! -L /etc/init.d/s-ui-agent ]]; then
            install_openrc_agent_service || return 1
        fi
    elif [[ ! -e $unit && ! -L $unit ]] && ! systemctl cat s-ui-agent.service >/dev/null 2>&1; then
        install_atomic s-ui-agent/s-ui-agent.service "$unit" 0644 || return 1
        systemctl daemon-reload || return 1
    fi
    if [[ $init_system == systemd && ( $role == all || -d /var/lib/s-ui ) ]]; then
        local dropin=/etc/systemd/system/s-ui-agent.service.d/runtime-lock.conf
        if [[ ! -e $dropin && ! -L $dropin ]]; then
            mkdir -p /etc/systemd/system/s-ui-agent.service.d || return 1
            printf '[Service]\nReadWritePaths=/var/lib/s-ui\n' >"$dropin" || return 1
            systemctl daemon-reload || return 1
        fi
    fi
    if [[ ! -f /usr/bin/s-ui ]] || ! grep -q '^role_command()' /usr/bin/s-ui || [[ ! -x /usr/local/s-ui/sui ]]; then
        install_atomic s-ui-agent/s-ui.sh /usr/bin/s-ui 0755 || return 1
    fi
    if [[ -f $bin ]] && ! cmp -s "$bin" s-ui-agent/s-ui-agent; then
        install_atomic "$bin" "$bin.previous" 0755 || return 1
    elif [[ ! -f $bin && -f $old_bin && ! -L $old_bin ]]; then
        install_atomic "$old_bin" "$bin.previous" 0755 || return 1
    fi
    install_atomic s-ui-agent/s-ui-agent "$bin" 0755 || return 1
    if [[ -f $old_bin || -L $old_bin ]]; then
        rm -f -- "$old_bin" || return 1
        migrated=1
    fi
    if [[ $init_system == openrc ]]; then
        if [[ -e /etc/init.d/s-ui-node-agent || -L /etc/init.d/s-ui-node-agent ]]; then
            if rc-update show default 2>/dev/null | grep -qw s-ui-node-agent; then
                old_enabled=enabled
            fi
            rc-update del s-ui-node-agent default >/dev/null 2>&1 || true
            mv -f /etc/init.d/s-ui-node-agent /etc/init.d/s-ui-node-agent.bak || return 1
            if [[ $old_enabled == enabled ]]; then
                rc-update add s-ui-agent default >/dev/null 2>&1 || true
            fi
            migrated=1
        fi
    elif [[ -e $old_unit || -L $old_unit ]]; then
        old_enabled=$(systemctl is-enabled s-ui-node-agent.service 2>/dev/null || true)
        systemctl disable s-ui-node-agent.service >/dev/null 2>&1 || true
        mv -f "$old_unit" "$old_unit.bak" || return 1
        systemctl daemon-reload || return 1
        if [[ $old_enabled == enabled ]]; then
            systemctl enable s-ui-agent.service >/dev/null 2>&1 || true
        fi
        migrated=1
    fi
    if [[ -S /run/s-ui/agent.sock ]]; then
        chgrp s-ui-agent /run/s-ui /run/s-ui/agent.sock 2>/dev/null || true
    fi
    if [[ $migrated == 1 ]]; then
        echo "Migrated legacy s-ui-node-agent to s-ui-agent. Previous binary saved as $bin.previous."
    fi
    echo "Agent $tag installed, stopped. Verify unit, agent.env (same-host: -panel-socket /run/s-ui/agent.sock), token or handoff and certificates. Only external mode needs a separate sing-box."
}

install_s-ui() {
    local tag=$1 arch_name archive_name archive sums base
    command -v flock >/dev/null || return 1
    exec 8>/run/s-ui-roles.lock && flock -n 8 || return 1
    arch_name=$(arch) || exit 1
    archive_name="s-ui-linux-$arch_name.tar.gz"
    echo "arch: $arch_name"

    # A private directory, not /tmp itself. The old path was predictable, so on
    # a shared host another user could pre-create the archive or the extracted
    # tree and have root install it.
    workdir=$(mktemp -d "${TMPDIR:-/tmp}/s-ui-install.XXXXXXXX") || exit 1
    trap 'rm -rf "$workdir"' EXIT
    cd "$workdir" || exit 1

    archive="$workdir/$archive_name"
    sums="$workdir/SHA256SUMS"
    base="https://github.com/$SUI_RELEASE_REPOSITORY/releases/download/$tag"

    printf "$(t begin_install)\n" "$tag"
    if ! fetch "$base/SHA256SUMS" "$sums"; then
        echo -e "${red}$(t sums_fetch_fail)${plain}" >&2
        exit 1
    fi
    if [[ $role == agent || $role == all ]]; then
        stage_agent && agent_preflight || return 1
        if [[ $role == agent ]]; then
            install_agent
            return $?
        fi
    fi
    if ! fetch "$base/$archive_name" "$archive"; then
        printf "${red}$(t download_ver_fail)${plain}\n" "$tag" >&2
        exit 1
    fi
    verify_checksum "$archive" "$sums" || exit 1

    if ! mkdir s-ui ||
       ! tar -xOzf "$archive" s-ui/sui >s-ui/sui ||
       ! tar -xOzf "$archive" s-ui/s-ui.sh >s-ui/s-ui.sh ||
       ! tar -xOzf "$archive" s-ui/s-ui.service >s-ui/s-ui.service; then
        echo -e "${red}$(t extract_fail)${plain}"
        df -h "$workdir" /usr/local 2>/dev/null
        exit 1
    fi
    if ! grep -Fqx "readonly SUI_RELEASE_REPOSITORY='$SUI_RELEASE_REPOSITORY'" s-ui/s-ui.sh ||
       ! bash -n s-ui/s-ui.sh; then
        printf 'The management script in %s does not support the custom release channel.\n' "$tag" >&2
        exit 1
    fi
    local version
    if ! chmod +x s-ui/sui s-ui/s-ui.sh || ! version=$(s-ui/sui -v) ||
       ! awk -v tag="$tag" '$1 == "S-UI" && $2 == "Release" && $3 == tag && NF == 3 { found = 1 } END { exit !found }' <<< "$version"; then
        echo -e "${red}$(t broken_bin)${plain}" >&2
        exit 1
    fi

    if ! grep -q '^role_command()' s-ui/s-ui.sh; then
        echo "This historical panel is not supported by this installer." >&2
        return 1
    fi
    if [[ $role == all ]]; then
        cmp -s s-ui-agent/s-ui.sh s-ui/s-ui.sh || return 1
    fi
    if [[ -e /usr/local/s-ui/ ]]; then
        echo "Existing panel detected. Retaining its current service mode and database."
        # Preserve the running service's configuration and database path.
        "$workdir/s-ui/sui" apply-upgrade "$init_system" /usr/local/s-ui/sui "$workdir/s-ui/s-ui.sh" || return $?
        if [[ $role == all ]]; then install_agent || return 1; fi
        return 0
    fi

    if [[ $init_system == openrc ]]; then
        if [[ -e /etc/init.d/s-ui ]]; then
            echo "Existing custom service found. Refusing a fresh panel install." >&2
            return 1
        fi
    else
        if systemctl cat s-ui.service >/dev/null 2>&1 || [[ -e /etc/systemd/system/s-ui.service ]]; then
            echo "Existing custom service found. Refusing a fresh panel install." >&2
            return 1
        fi
        sed -i '/^\[Service\]$/a Environment=SUI_MODE=controller' s-ui/s-ui.service || return 1
        grep -qx 'Environment=SUI_MODE=controller' s-ui/s-ui.service || return 1
        if [[ $role == all ]]; then
            sed -i '/^Environment=SUI_MODE=controller$/a Environment=SUI_AGENT_SOCKET=/run/s-ui/agent.sock' s-ui/s-ui.service || return 1
            sed -i '/^Environment=SUI_AGENT_SOCKET=\/run\/s-ui\/agent.sock$/a RuntimeDirectory=s-ui' s-ui/s-ui.service || return 1
            sed -i '/^RuntimeDirectory=s-ui$/a RuntimeDirectoryMode=0750' s-ui/s-ui.service || return 1
            sed -i '/^RuntimeDirectoryMode=0750$/a ExecStartPost=/bin/sh -c '\''for i in 1 2 3 4 5 6 7 8 9 10; do [ -S /run/s-ui/agent.sock ] && chgrp s-ui-agent /run/s-ui /run/s-ui/agent.sock 2>/dev/null && exit 0; sleep 0.2; done; exit 0'\''' s-ui/s-ui.service || return 1
            grep -qx 'Environment=SUI_AGENT_SOCKET=/run/s-ui/agent.sock' s-ui/s-ui.service || return 1
        fi
    fi

    if ! cp -rf s-ui /usr/local/; then
        echo -e "${red}$(t extract_fail)${plain}"
        df -h /usr/local 2>/dev/null
        exit 1
    fi
    cp s-ui/s-ui.sh /usr/bin/s-ui || exit 1
    if [[ $init_system == systemd ]]; then
        cp -f s-ui/*.service /etc/systemd/system/ || exit 1
    fi

    config_after_install || exit 1
    if [[ $init_system == openrc ]]; then
        install_openrc_service || exit 1
        rc-update add s-ui default || exit 1
        rc-service s-ui restart || exit 1
    else
        systemctl daemon-reload || exit 1
        systemctl enable s-ui --now || exit 1
    fi

    if [[ $role == all ]]; then install_agent || return 1; fi
    printf '%b\n' "${green}s-ui $tag${plain} $(t install_finished)"
    echo -e "$(t access_panel)${green}"
    /usr/local/s-ui/sui uri
    echo -e "${plain}"
    echo -e ""
    s-ui help
}

echo -e "${green}$(t executing)${plain}"
install_s-ui "$release_tag"
