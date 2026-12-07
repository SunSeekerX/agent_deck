; AgentDeck Windows NSIS 16 语安装包与平滑覆盖升级脚本
; 默认安装到当前用户目录 ($LOCALAPPDATA\Programs\AgentDeck)，无需管理员 UAC 弹窗；
; 覆盖升级时仅替换二进制、lib\ 原生动态库与 resources\，绝不破坏 %APPDATA%\agent_deck 用户数据。

Unicode True
!include "MUI2.nsh"
!include "LogicLib.nsh"
!include "FileFunc.nsh"

!ifndef APP_VERSION
  !define APP_VERSION "1"
!endif
!ifndef STAGE_DIR
  !error "STAGE_DIR must be defined via /DSTAGE_DIR=..."
!endif
!ifndef OUT_FILE
  !error "OUT_FILE must be defined via /DOUT_FILE=..."
!endif

!define APP_NAME "AgentDeck"
!define APP_DIR_NAME "agent_deck"
!define APP_DISPLAY_NAME "AgentDeck"
!define APP_PUBLISHER "AgentDeck"
!define APP_EXE "agent_deck.exe"
!define UNINSTALL_REG_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\AgentDeck"
!define RUN_REG_KEY "Software\Microsoft\Windows\CurrentVersion\Run"
!define CTX_DIR_REG_KEY "Software\Classes\Directory\shell\AgentDeck"
!define CTX_BG_REG_KEY "Software\Classes\Directory\Background\shell\AgentDeck"

Name "${APP_DISPLAY_NAME} v${APP_VERSION}"
OutFile "${OUT_FILE}"
InstallDir "$LOCALAPPDATA\Programs\${APP_DIR_NAME}"
InstallDirRegKey HKCU "${UNINSTALL_REG_KEY}" "InstallLocation"
RequestExecutionLevel user
!ifdef COMP_ULTRA
  SetCompressor /SOLID lzma
!else
  SetCompressor zlib
!endif

!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN "$INSTDIR\${APP_EXE}"
!define MUI_FINISHPAGE_RUN_TEXT "$(FINISH_RUN_TEXT)"

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

; 全量内置 16 种语言（含 RTL 阿拉伯语）
!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "TradChinese"
!insertmacro MUI_LANGUAGE "Japanese"
!insertmacro MUI_LANGUAGE "Korean"
!insertmacro MUI_LANGUAGE "German"
!insertmacro MUI_LANGUAGE "French"
!insertmacro MUI_LANGUAGE "Spanish"
!insertmacro MUI_LANGUAGE "PortugueseBR"
!insertmacro MUI_LANGUAGE "Russian"
!insertmacro MUI_LANGUAGE "Italian"
!insertmacro MUI_LANGUAGE "Polish"
!insertmacro MUI_LANGUAGE "Vietnamese"
!insertmacro MUI_LANGUAGE "Indonesian"
!insertmacro MUI_LANGUAGE "Turkish"
!insertmacro MUI_LANGUAGE "Arabic"

; --- 16 语界面文案 (LangString) ---

; 1. SimpChinese (zh-Hans)
LangString SEC_CORE_NAME ${LANG_SIMPCHINESE} "主程序与原生数据引擎（必选）"
LangString SEC_DESKTOP_NAME ${LANG_SIMPCHINESE} "创建桌面快捷方式"
LangString SEC_CONTEXT_MENU_NAME ${LANG_SIMPCHINESE} "添加到资源管理器右键菜单（在 AgentDeck 终端打开）"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_SIMPCHINESE} "在 AgentDeck 终端打开"
LangString SEC_STARTUP_NAME ${LANG_SIMPCHINESE} "开机自动启动"
LangString FINISH_RUN_TEXT ${LANG_SIMPCHINESE} "立即启动 AgentDeck"
LangString UNINSTALL_DATA_PROMPT ${LANG_SIMPCHINESE} "是否同时删除用户数据目录 (%APPDATA%\agent_deck，包含配置、SSH 凭据、备份与索引)？$\r$\n$\r$\n建议选择「否」以便下次安装无缝保留全部数据。"

; 2. English (en)
LangString SEC_CORE_NAME ${LANG_ENGLISH} "Core Application & Native Data Engine (Required)"
LangString SEC_DESKTOP_NAME ${LANG_ENGLISH} "Create Desktop Shortcut"
LangString SEC_CONTEXT_MENU_NAME ${LANG_ENGLISH} "Add Explorer Context Menu (Open in AgentDeck Terminal)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_ENGLISH} "Open in AgentDeck Terminal"
LangString SEC_STARTUP_NAME ${LANG_ENGLISH} "Launch Automatically at Startup"
LangString FINISH_RUN_TEXT ${LANG_ENGLISH} "Launch AgentDeck now"
LangString UNINSTALL_DATA_PROMPT ${LANG_ENGLISH} "Remove the user data directory (%APPDATA%\agent_deck, including settings, SSH credentials, backups, and search indexes)?$\r$\n$\r$\nChoose 'No' to preserve your data for future installations."

; 3. TradChinese (zh-Hant)
LangString SEC_CORE_NAME ${LANG_TRADCHINESE} "主程式與原生資料引擎（必選）"
LangString SEC_DESKTOP_NAME ${LANG_TRADCHINESE} "建立桌面捷徑"
LangString SEC_CONTEXT_MENU_NAME ${LANG_TRADCHINESE} "加入檔案總管右鍵選單（在 AgentDeck 終端開啟）"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_TRADCHINESE} "在 AgentDeck 終端開啟"
LangString SEC_STARTUP_NAME ${LANG_TRADCHINESE} "開機自動啟動"
LangString FINISH_RUN_TEXT ${LANG_TRADCHINESE} "立即啟動 AgentDeck"
LangString UNINSTALL_DATA_PROMPT ${LANG_TRADCHINESE} "是否同時刪除使用者資料目錄 (%APPDATA%\agent_deck，包含設定、SSH 憑證、備份與索引)？$\r$\n$\r$\n建議選擇「否」以便下次安裝無縫保留全部資料。"

; 4. Japanese (ja)
LangString SEC_CORE_NAME ${LANG_JAPANESE} "本体アプリケーションとネイティブデータエンジン（必須）"
LangString SEC_DESKTOP_NAME ${LANG_JAPANESE} "デスクトップにショートカットを作成"
LangString SEC_CONTEXT_MENU_NAME ${LANG_JAPANESE} "エクスプローラーの右クリックメニューに追加 (AgentDeck ターミナルで開く)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_JAPANESE} "AgentDeck ターミナルで開く"
LangString SEC_STARTUP_NAME ${LANG_JAPANESE} "Windows 起動時に自動起動"
LangString FINISH_RUN_TEXT ${LANG_JAPANESE} "今すぐ AgentDeck を起動"
LangString UNINSTALL_DATA_PROMPT ${LANG_JAPANESE} "ユーザーデータディレクトリ (%APPDATA%\agent_deck：設定、SSH 認証情報、バックアップ、インデックス) も削除しますか？$\r$\n$\r$\n再インストール時にデータを引き継ぐには「いいえ」をおすすめします。"

; 5. Korean (ko)
LangString SEC_CORE_NAME ${LANG_KOREAN} "기본 프로그램 및 네이티브 데이터 엔진 (필수)"
LangString SEC_DESKTOP_NAME ${LANG_KOREAN} "바탕 화면 바로 가기 만들기"
LangString SEC_CONTEXT_MENU_NAME ${LANG_KOREAN} "탐색기 마우스 오른쪽 버튼 메뉴 추가 (AgentDeck 터미널에서 열기)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_KOREAN} "AgentDeck 터미널에서 열기"
LangString SEC_STARTUP_NAME ${LANG_KOREAN} "Windows 시작 시 자동 실행"
LangString FINISH_RUN_TEXT ${LANG_KOREAN} "지금 AgentDeck 실행"
LangString UNINSTALL_DATA_PROMPT ${LANG_KOREAN} "사용자 데이터 디렉터리(%APPDATA%\agent_deck: 설정, SSH 자격 증명, 백업, 인덱스 포함)도 삭제하시겠습니까?$\r$\n$\r$\n다음 설치 시 모든 데이터를 유지하려면 '아니요'를 선택하는 것이 좋습니다."

; 6. German (de)
LangString SEC_CORE_NAME ${LANG_GERMAN} "Hauptprogramm & native Daten-Engine (Erforderlich)"
LangString SEC_DESKTOP_NAME ${LANG_GERMAN} "Desktop-Verknüpfung erstellen"
LangString SEC_CONTEXT_MENU_NAME ${LANG_GERMAN} "Explorer-Kontextmenü hinzufügen (In AgentDeck-Terminal öffnen)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_GERMAN} "In AgentDeck-Terminal öffnen"
LangString SEC_STARTUP_NAME ${LANG_GERMAN} "Beim Systemstart automatisch starten"
LangString FINISH_RUN_TEXT ${LANG_GERMAN} "AgentDeck jetzt starten"
LangString UNINSTALL_DATA_PROMPT ${LANG_GERMAN} "Benutzerdatenverzeichnis (%APPDATA%\agent_deck mit Einstellungen, SSH-Zugangsdaten, Backups und Indizes) ebenfalls löschen?$\r$\n$\r$\nWählen Sie 'Nein', um Ihre Daten für zukünftige Installationen zu behalten."

; 7. French (fr)
LangString SEC_CORE_NAME ${LANG_FRENCH} "Application principale et moteur de données natif (Requis)"
LangString SEC_DESKTOP_NAME ${LANG_FRENCH} "Créer un raccourci sur le Bureau"
LangString SEC_CONTEXT_MENU_NAME ${LANG_FRENCH} "Ajouter au menu contextuel de l'Explorateur (Ouvrir dans AgentDeck Terminal)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_FRENCH} "Ouvrir dans AgentDeck Terminal"
LangString SEC_STARTUP_NAME ${LANG_FRENCH} "Lancer automatiquement au démarrage"
LangString FINISH_RUN_TEXT ${LANG_FRENCH} "Lancer AgentDeck maintenant"
LangString UNINSTALL_DATA_PROMPT ${LANG_FRENCH} "Supprimer également le répertoire de données utilisateur (%APPDATA%\agent_deck : paramètres, identifiants SSH, sauvegardes et index) ?$\r$\n$\r$\nChoisissez 'Non' pour conserver vos données lors d'une réinstallation."

; 8. Spanish (es)
LangString SEC_CORE_NAME ${LANG_SPANISH} "Aplicación principal y motor de datos nativo (Obligatorio)"
LangString SEC_DESKTOP_NAME ${LANG_SPANISH} "Crear acceso directo en el Escritorio"
LangString SEC_CONTEXT_MENU_NAME ${LANG_SPANISH} "Agregar al menú contextual del Explorador (Abrir en AgentDeck Terminal)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_SPANISH} "Abrir en AgentDeck Terminal"
LangString SEC_STARTUP_NAME ${LANG_SPANISH} "Iniciar automáticamente con Windows"
LangString FINISH_RUN_TEXT ${LANG_SPANISH} "Iniciar AgentDeck ahora"
LangString UNINSTALL_DATA_PROMPT ${LANG_SPANISH} "¿Desea eliminar también el directorio de datos de usuario (%APPDATA%\agent_deck, incluidos ajustes, credenciales SSH, copias de seguridad e índices)?$\r$\n$\r$\nSe recomienda elegir 'No' para conservar sus datos en futuras instalaciones."

; 9. PortugueseBR (pt-BR)
LangString SEC_CORE_NAME ${LANG_PORTUGUESEBR} "Aplicativo principal e motor de dados nativo (Obrigatório)"
LangString SEC_DESKTOP_NAME ${LANG_PORTUGUESEBR} "Criar atalho na Área de Trabalho"
LangString SEC_CONTEXT_MENU_NAME ${LANG_PORTUGUESEBR} "Adicionar ao menu de contexto do Explorer (Abrir no AgentDeck Terminal)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_PORTUGUESEBR} "Abrir no AgentDeck Terminal"
LangString SEC_STARTUP_NAME ${LANG_PORTUGUESEBR} "Iniciar automaticamente com o Windows"
LangString FINISH_RUN_TEXT ${LANG_PORTUGUESEBR} "Iniciar o AgentDeck agora"
LangString UNINSTALL_DATA_PROMPT ${LANG_PORTUGUESEBR} "Deseja remover também o diretório de dados do usuário (%APPDATA%\agent_deck, incluindo configurações, credenciais SSH, backups e índices)?$\r$\n$\r$\nEscolha 'Não' para manter seus dados em instalações futuras."

; 10. Russian (ru)
LangString SEC_CORE_NAME ${LANG_RUSSIAN} "Основная программа и нативный движок данных (Обязательно)"
LangString SEC_DESKTOP_NAME ${LANG_RUSSIAN} "Создать ярлык на рабочем столе"
LangString SEC_CONTEXT_MENU_NAME ${LANG_RUSSIAN} "Добавить в контекстное меню Проводника (Открыть в терминале AgentDeck)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_RUSSIAN} "Открыть в терминале AgentDeck"
LangString SEC_STARTUP_NAME ${LANG_RUSSIAN} "Запускать автоматически при входе в систему"
LangString FINISH_RUN_TEXT ${LANG_RUSSIAN} "Запустить AgentDeck сейчас"
LangString UNINSTALL_DATA_PROMPT ${LANG_RUSSIAN} "Удалить также каталог пользовательских данных (%APPDATA%\agent_deck: настройки, учётные данные SSH, резервные копии и индексы)?$\r$\n$\r$\nРекомендуется выбрать 'Нет', чтобы сохранить данные для будущих установок."

; 11. Italian (it)
LangString SEC_CORE_NAME ${LANG_ITALIAN} "Applicazione principale e motore dati nativo (Obbligatorio)"
LangString SEC_DESKTOP_NAME ${LANG_ITALIAN} "Crea collegamento sul Desktop"
LangString SEC_CONTEXT_MENU_NAME ${LANG_ITALIAN} "Aggiungi al menu contestuale di Esplora file (Apri in AgentDeck Terminal)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_ITALIAN} "Apri in AgentDeck Terminal"
LangString SEC_STARTUP_NAME ${LANG_ITALIAN} "Avvia automaticamente con Windows"
LangString FINISH_RUN_TEXT ${LANG_ITALIAN} "Avvia AgentDeck ora"
LangString UNINSTALL_DATA_PROMPT ${LANG_ITALIAN} "Eliminare anche la directory dei dati utente (%APPDATA%\agent_deck, incluse impostazioni, credenziali SSH, backup e indici)?$\r$\n$\r$\nScegli 'No' per conservare tutti i dati per future installazioni."

; 12. Polish (pl)
LangString SEC_CORE_NAME ${LANG_POLISH} "Aplikacja główna i natywny silnik danych (Wymagane)"
LangString SEC_DESKTOP_NAME ${LANG_POLISH} "Utwórz skrót na pulpicie"
LangString SEC_CONTEXT_MENU_NAME ${LANG_POLISH} "Dodaj do menu kontekstowego Eksploratora (Otwórz w terminalu AgentDeck)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_POLISH} "Otwórz w terminalu AgentDeck"
LangString SEC_STARTUP_NAME ${LANG_POLISH} "Uruchamiaj automatycznie przy starcie systemu"
LangString FINISH_RUN_TEXT ${LANG_POLISH} "Uruchom AgentDeck teraz"
LangString UNINSTALL_DATA_PROMPT ${LANG_POLISH} "Czy usunąć również katalog danych użytkownika (%APPDATA%\agent_deck, w tym ustawienia, dane logowania SSH, kopie zapasowe i indeksy)?$\r$\n$\r$\nZalecamy wybranie 'Nie', aby zachować dane dla kolejnych instalacji."

; 13. Vietnamese (vi)
LangString SEC_CORE_NAME ${LANG_VIETNAMESE} "Ứng dụng chính và bộ máy dữ liệu gốc (Bắt buộc)"
LangString SEC_DESKTOP_NAME ${LANG_VIETNAMESE} "Tạo lối tắt trên Màn hình nền"
LangString SEC_CONTEXT_MENU_NAME ${LANG_VIETNAMESE} "Thêm vào menu chuột phải Explorer (Mở trong AgentDeck Terminal)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_VIETNAMESE} "Mở trong AgentDeck Terminal"
LangString SEC_STARTUP_NAME ${LANG_VIETNAMESE} "Tự động khởi chạy cùng Windows"
LangString FINISH_RUN_TEXT ${LANG_VIETNAMESE} "Khởi chạy AgentDeck ngay"
LangString UNINSTALL_DATA_PROMPT ${LANG_VIETNAMESE} "Bạn có muốn xóa luôn thư mục dữ liệu người dùng (%APPDATA%\agent_deck, gồm cấu hình, thông tin SSH, bản sao lưu và chỉ mục)?$\r$\n$\r$\nNên chọn 'No' để giữ lại toàn bộ dữ liệu cho lần cài đặt sau."

; 14. Indonesian (id)
LangString SEC_CORE_NAME ${LANG_INDONESIAN} "Aplikasi Utama & Mesin Data Nativ (Wajib)"
LangString SEC_DESKTOP_NAME ${LANG_INDONESIAN} "Buat Pintasan Desktop"
LangString SEC_CONTEXT_MENU_NAME ${LANG_INDONESIAN} "Tambahkan ke Menu Konteks Explorer (Buka di AgentDeck Terminal)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_INDONESIAN} "Buka di AgentDeck Terminal"
LangString SEC_STARTUP_NAME ${LANG_INDONESIAN} "Jalankan Otomatis Saat Startup"
LangString FINISH_RUN_TEXT ${LANG_INDONESIAN} "Jalankan AgentDeck sekarang"
LangString UNINSTALL_DATA_PROMPT ${LANG_INDONESIAN} "Hapus juga direktori data pengguna (%APPDATA%\agent_deck, termasuk pengaturan, kredensial SSH, cadangan, dan indeks)?$\r$\n$\r$\nPilih 'Tidak' untuk menyimpan seluruh data Anda bagi pemasangan berikutnya."

; 15. Turkish (tr)
LangString SEC_CORE_NAME ${LANG_TURKISH} "Ana Uygulama ve Yerel Veri Motoru (Gerekli)"
LangString SEC_DESKTOP_NAME ${LANG_TURKISH} "Masaüstü Kısayolu Oluştur"
LangString SEC_CONTEXT_MENU_NAME ${LANG_TURKISH} "Gezgin Sağ Tık Menüsüne Ekle (AgentDeck Terminal'de Aç)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_TURKISH} "AgentDeck Terminal'de Aç"
LangString SEC_STARTUP_NAME ${LANG_TURKISH} "Windows Başlangıcında Otomatik Başlat"
LangString FINISH_RUN_TEXT ${LANG_TURKISH} "AgentDeck uygulamasını şimdi başlat"
LangString UNINSTALL_DATA_PROMPT ${LANG_TURKISH} "Kullanıcı veri dizini (%APPDATA%\agent_deck: ayarlar, SSH kimlik bilgileri, yedekler ve dizinler) de silinsin mi?$\r$\n$\r$\nGelecekteki kurulumlarda verilerinizi korumak için 'Hayır' seçeneğini seçmeniz önerilir."

; 16. Arabic (ar - RTL)
LangString SEC_CORE_NAME ${LANG_ARABIC} "البرنامج الرئيسي ومحرك البيانات الأصلي (مطلوب)"
LangString SEC_DESKTOP_NAME ${LANG_ARABIC} "إنشاء اختصار على سطح المكتب"
LangString SEC_CONTEXT_MENU_NAME ${LANG_ARABIC} "إضافة إلى قائمة سياق المستكشف (فتح في طرفية AgentDeck)"
LangString CONTEXT_MENU_OPEN_TERMINAL ${LANG_ARABIC} "فتح في طرفية AgentDeck"
LangString SEC_STARTUP_NAME ${LANG_ARABIC} "التشغيل التلقائي عند بدء تشغيل النظام"
LangString FINISH_RUN_TEXT ${LANG_ARABIC} "تشغيل AgentDeck الآن"
LangString UNINSTALL_DATA_PROMPT ${LANG_ARABIC} "هل تريد أيضاً حذف مجلد بيانات المستخدم (%APPDATA%\agent_deck، بما في ذلك الإعدادات وبيانات اعتماد SSH والنسخ الاحتياطية والفهارس)؟$\r$\n$\r$\nيُنصح باختيار 'لا' للاحتفاظ ببياناتك للتثبيتات المستقبلية."

; 按 Windows UI 语言自动匹配最接近的内置安装语言（无弹窗，兼容 /S 静默升级）
!macro SELECT_UI_LANGUAGE
  Push $0
  Push $1
  System::Call 'kernel32::GetUserDefaultUILanguage() i .r0'
  IntOp $0 $0 & 65535
  IntOp $1 $0 & 1023
  ${Switch} $1
    ${Case} 4 ; Chinese (zh-CN / zh-SG -> SimpChinese; zh-TW / zh-HK / zh-MO -> TradChinese)
      ${If} $0 = 2052
      ${OrIf} $0 = 4100
        StrCpy $LANGUAGE ${LANG_SIMPCHINESE}
      ${Else}
        StrCpy $LANGUAGE ${LANG_TRADCHINESE}
      ${EndIf}
      ${Break}
    ${Case} 9 ; English
      StrCpy $LANGUAGE ${LANG_ENGLISH}
      ${Break}
    ${Case} 17 ; Japanese
      StrCpy $LANGUAGE ${LANG_JAPANESE}
      ${Break}
    ${Case} 18 ; Korean
      StrCpy $LANGUAGE ${LANG_KOREAN}
      ${Break}
    ${Case} 7 ; German
      StrCpy $LANGUAGE ${LANG_GERMAN}
      ${Break}
    ${Case} 12 ; French
      StrCpy $LANGUAGE ${LANG_FRENCH}
      ${Break}
    ${Case} 10 ; Spanish
      StrCpy $LANGUAGE ${LANG_SPANISH}
      ${Break}
    ${Case} 22 ; Portuguese
      StrCpy $LANGUAGE ${LANG_PORTUGUESEBR}
      ${Break}
    ${Case} 25 ; Russian
      StrCpy $LANGUAGE ${LANG_RUSSIAN}
      ${Break}
    ${Case} 16 ; Italian
      StrCpy $LANGUAGE ${LANG_ITALIAN}
      ${Break}
    ${Case} 21 ; Polish
      StrCpy $LANGUAGE ${LANG_POLISH}
      ${Break}
    ${Case} 42 ; Vietnamese
      StrCpy $LANGUAGE ${LANG_VIETNAMESE}
      ${Break}
    ${Case} 33 ; Indonesian
      StrCpy $LANGUAGE ${LANG_INDONESIAN}
      ${Break}
    ${Case} 31 ; Turkish
      StrCpy $LANGUAGE ${LANG_TURKISH}
      ${Break}
    ${Case} 1 ; Arabic
      StrCpy $LANGUAGE ${LANG_ARABIC}
      ${Break}
    ${Default}
      StrCpy $LANGUAGE ${LANG_ENGLISH}
      ${Break}
  ${EndSwitch}
  Pop $1
  Pop $0
!macroend

Function .onInit
  !insertmacro SELECT_UI_LANGUAGE
FunctionEnd

Function un.onInit
  !insertmacro SELECT_UI_LANGUAGE
FunctionEnd

; 仅优雅关闭属于当前 $INSTDIR 安装路径的 agent_deck.exe 实例：
; 通过嵌入脚本按 ExecutablePath 精确匹配 PID，先发送 CloseMainWindow() 并最多等待 10 秒让配置落盘与数据库安全关闭，
; 绝不按进程名误杀其他路径下的便携副本或自定义实例；超时仍未退出（如关闭到托盘或正在处理保存失败）时绝不强杀，
; 静默模式 (/S) 直接中止，交互模式提示用户从系统托盘彻底退出后重试。
!macro STOP_INSTDIR_INSTANCE TAG
  InitPluginsDir
  File "/oname=$PLUGINSDIR\stop_instdir_instance.ps1" "stop_instdir_instance.ps1"
stop_retry_${TAG}:
  nsExec::ExecToStack 'powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "$PLUGINSDIR\stop_instdir_instance.ps1" -TargetExePath "$INSTDIR\${APP_EXE}" -GraceSeconds 10'
  Pop $0
  Pop $1
  IntCmp $0 0 stop_done_${TAG}
  IfSilent stop_abort_${TAG}
  MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "AgentDeck ($INSTDIR\${APP_EXE}) is still running.$\r$\nPlease exit it completely from the system tray (or finish saving settings) and click Retry." IDRETRY stop_retry_${TAG}
stop_abort_${TAG}:
  Delete "$PLUGINSDIR\stop_instdir_instance.ps1"
  Abort "AgentDeck is still running in $INSTDIR; aborted without force-killing."
stop_done_${TAG}:
  Delete "$PLUGINSDIR\stop_instdir_instance.ps1"
  Sleep 300
!macroend

Section "!$(SEC_CORE_NAME)" SecCore
  SectionIn RO

  !insertmacro STOP_INSTDIR_INSTANCE install

  SetOutPath "$INSTDIR"
  File "${STAGE_DIR}\${APP_EXE}"

  ; 统一将所有外挂原生库落盘至 $INSTDIR\lib 目录
  SetOutPath "$INSTDIR\lib"
  File /nonfatal /r "${STAGE_DIR}\lib\*.*"

  ; 静态资源目录
  SetOutPath "$INSTDIR\resources"
  File /nonfatal /r "${STAGE_DIR}\resources\*.*"

  ; 清除旧版可能残留在安装根目录的 portable.flag 与旧 DLL
  Delete "$INSTDIR\portable.flag"
  Delete "$INSTDIR\ghostty-vt.dll"
  Delete "$INSTDIR\zvec_c_api.dll"

  SetOutPath "$INSTDIR"
  WriteUninstaller "$INSTDIR\Uninstall.exe"

  ; 写入 Windows 应用和功能卸载信息（支持平滑覆盖升级版本号追踪）
  WriteRegStr HKCU "${UNINSTALL_REG_KEY}" "DisplayName" "${APP_DISPLAY_NAME}"
  WriteRegStr HKCU "${UNINSTALL_REG_KEY}" "DisplayVersion" "${APP_VERSION}"
  WriteRegStr HKCU "${UNINSTALL_REG_KEY}" "Publisher" "${APP_PUBLISHER}"
  WriteRegStr HKCU "${UNINSTALL_REG_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL_REG_KEY}" "DisplayIcon" "$INSTDIR\${APP_EXE}"
  WriteRegStr HKCU "${UNINSTALL_REG_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKCU "${UNINSTALL_REG_KEY}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINSTALL_REG_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL_REG_KEY}" "NoRepair" 1

  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  IntFmt $0 "0x%08X" $0
  WriteRegDWORD HKCU "${UNINSTALL_REG_KEY}" "EstimatedSize" "$0"

  ; 开始菜单快捷方式（固定语言无关文件名，防跨语言卸载残留，并清理旧版中文快捷方式）
  CreateDirectory "$SMPROGRAMS\${APP_NAME}"
  Delete "$SMPROGRAMS\${APP_NAME}\AgentDeck 智能体控制台.lnk"
  Delete "$SMPROGRAMS\${APP_NAME}\卸载 ${APP_NAME}.lnk"
  CreateShortCut "$SMPROGRAMS\${APP_NAME}\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}" "" "$INSTDIR\${APP_EXE}" 0
  CreateShortCut "$SMPROGRAMS\${APP_NAME}\Uninstall ${APP_NAME}.lnk" "$INSTDIR\Uninstall.exe" "" "$INSTDIR\Uninstall.exe" 0
SectionEnd

Section "$(SEC_DESKTOP_NAME)" SecDesktop
  Delete "$DESKTOP\AgentDeck 智能体控制台.lnk"
  CreateShortCut "$DESKTOP\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}" "" "$INSTDIR\${APP_EXE}" 0
SectionEnd

Section "$(SEC_CONTEXT_MENU_NAME)" SecContextMenu
  ; 写入当前用户 HKCU 资源管理器右键菜单（免管理员 UAC），支持在文件夹与空白背景处一键打开 AgentDeck 终端
  WriteRegStr HKCU "${CTX_DIR_REG_KEY}" "" "$(CONTEXT_MENU_OPEN_TERMINAL)"
  WriteRegStr HKCU "${CTX_DIR_REG_KEY}" "Icon" "$INSTDIR\${APP_EXE},0"
  WriteRegStr HKCU "${CTX_DIR_REG_KEY}\command" "" '"$INSTDIR\${APP_EXE}" term new-tab -d "%V"'

  WriteRegStr HKCU "${CTX_BG_REG_KEY}" "" "$(CONTEXT_MENU_OPEN_TERMINAL)"
  WriteRegStr HKCU "${CTX_BG_REG_KEY}" "Icon" "$INSTDIR\${APP_EXE},0"
  WriteRegStr HKCU "${CTX_BG_REG_KEY}\command" "" '"$INSTDIR\${APP_EXE}" term new-tab -d "%V"'
SectionEnd

Section /o "$(SEC_STARTUP_NAME)" SecStartup
  WriteRegStr HKCU "${RUN_REG_KEY}" "${APP_NAME}" '"$INSTDIR\${APP_EXE}"'
SectionEnd

Section "Uninstall"
  !insertmacro STOP_INSTDIR_INSTANCE uninstall

  Delete "$DESKTOP\${APP_NAME}.lnk"
  Delete "$DESKTOP\AgentDeck 智能体控制台.lnk"
  RMDir /r "$SMPROGRAMS\${APP_NAME}"
  DeleteRegValue HKCU "${RUN_REG_KEY}" "${APP_NAME}"
  DeleteRegKey HKCU "${CTX_DIR_REG_KEY}"
  DeleteRegKey HKCU "${CTX_BG_REG_KEY}"
  DeleteRegKey HKCU "${UNINSTALL_REG_KEY}"

  Delete "$INSTDIR\${APP_EXE}"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir /r "$INSTDIR\lib"
  RMDir /r "$INSTDIR\resources"
  RMDir "$INSTDIR"

  ; 默认保留 %APPDATA%\agent_deck 用户配置、数据库、快照与备份；仅在非静默且用户明确确认时清理
  IfSilent skip_data_prompt
  MessageBox MB_YESNO|MB_ICONQUESTION|MB_DEFBUTTON2 "$(UNINSTALL_DATA_PROMPT)" IDYES remove_user_data IDNO skip_data_prompt
  remove_user_data:
    RMDir /r "$APPDATA\agent_deck"
  skip_data_prompt:
SectionEnd
