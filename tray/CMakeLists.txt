cmake_minimum_required(VERSION 3.16)
project(K2ctl VERSION 0.2.0 LANGUAGES C CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_C_STANDARD 11)
set(CMAKE_AUTOMOC ON)

find_package(Qt6 REQUIRED COMPONENTS Widgets Network)
# The camera page shows stills from k2cam. With Qt WebEngine it can also embed the dashboard's
# WebRTC live view; without it the live view opens in the browser.
option(K2CTL_WEBENGINE "Embed the WebRTC live view with Qt WebEngine when it is installed" ON)
if(K2CTL_WEBENGINE)
  find_package(Qt6 QUIET COMPONENTS WebEngineWidgets)
endif()

# openk2's toolpath parser and rasteriser, compiled in as C (it is self-contained: libc only).
set(TOOLPATH_DIR "${CMAKE_CURRENT_SOURCE_DIR}/../os/screen/src")

set(SOURCES
  main.cpp
  util.h
  page.h
  appicon.h appicon.cpp
  appsettings.h appsettings.cpp
  secretstore.h secretstore.cpp
  client.h client.cpp
  theme.h theme.cpp
  symbols.h symbols.cpp
  toast.h toast.cpp
  charts.h charts.cpp
  tray.h tray.cpp
  mainwindow.h mainwindow.cpp
  overview.h overview.cpp
  modelpage.h modelpage.cpp
  timelapsepage.h timelapsepage.cpp
  camerapage.h camerapage.cpp
  cfspage.h cfspage.cpp
  costpage.h costpage.cpp
  sensorspage.h sensorspage.cpp
  sensorgraphic.h sensorgraphic.cpp
  sharepage.h sharepage.cpp
  settingspage.h settingspage.cpp
  aboutpage.h aboutpage.cpp
  macnative.h macnative.cpp
  "${TOOLPATH_DIR}/toolpath.c" "${TOOLPATH_DIR}/toolpath.h"
)

# The app icon is the repo's one icon (assets/k2ctl-icon-master.png, 2048 px); the 1024 px copy is
# compiled in as a Qt resource (":/k2ctl-icon-1024.png") for the window, the Dock and the About
# page. The menu bar and tray glyphs are still drawn in code (appicon.cpp, symbols.cpp).
set(ASSETS_DIR "${CMAKE_CURRENT_SOURCE_DIR}/../assets")
set(APP_ICON_PNG "${ASSETS_DIR}/k2ctl-icon-1024.png")

if(APPLE)
  enable_language(OBJC)
  list(APPEND SOURCES macnative_mac.m)
  set(MACOSX_BUNDLE_ICON_FILE K2ctl.icns)
  # tools/package-macos.sh writes K2ctl.icns (sips + iconutil from the assets PNG) into the build
  # dir; a configure after that finds it and puts it in the bundle.
  set(ICNS "${CMAKE_CURRENT_BINARY_DIR}/K2ctl.icns")
  if(EXISTS "${ICNS}")
    set_source_files_properties("${ICNS}" PROPERTIES MACOSX_PACKAGE_LOCATION Resources)
    list(APPEND SOURCES "${ICNS}")
  endif()
  add_executable(K2ctl MACOSX_BUNDLE ${SOURCES})
  set_target_properties(K2ctl PROPERTIES
    MACOSX_BUNDLE_INFO_PLIST "${CMAKE_CURRENT_SOURCE_DIR}/Info.plist.in"
    MACOSX_BUNDLE_GUI_IDENTIFIER com.falcontechnix.K2ctl
    MACOSX_BUNDLE_BUNDLE_NAME K2ctl
    MACOSX_BUNDLE_SHORT_VERSION_STRING ${PROJECT_VERSION}
    MACOSX_BUNDLE_BUNDLE_VERSION ${PROJECT_VERSION})
  target_link_libraries(K2ctl PRIVATE "-framework Security" "-framework CoreFoundation" "-framework AppKit" "-framework VideoToolbox" "-framework CoreMedia" "-framework CoreVideo")
elseif(WIN32)
  add_executable(K2ctl WIN32 ${SOURCES})
  target_link_libraries(K2ctl PRIVATE advapi32)
else()
  add_executable(K2ctl ${SOURCES})
endif()

# (no -I on that directory: it has its own locale.h, which would shadow libc++'s; modelpage.cpp
# includes toolpath.h by path)
target_compile_definitions(K2ctl PRIVATE K2CTL_VERSION="${PROJECT_VERSION}")
qt_add_resources(K2ctl "appicon" PREFIX "/" BASE "${ASSETS_DIR}" FILES "${APP_ICON_PNG}")
target_link_libraries(K2ctl PRIVATE Qt6::Widgets Qt6::Network)
if(TARGET Qt6::WebEngineWidgets)
  message(STATUS "K2ctl: Qt WebEngine found, the camera page can embed the WebRTC live view")
  target_compile_definitions(K2ctl PRIVATE K2CTL_WEBENGINE=1)
  target_link_libraries(K2ctl PRIVATE Qt6::WebEngineWidgets)
else()
  message(STATUS "K2ctl: no Qt WebEngine, the camera page shows stills (live view opens in the browser)")
endif()
if(UNIX AND NOT APPLE)
  target_link_libraries(K2ctl PRIVATE m)
endif()

include(GNUInstallDirs)
install(TARGETS K2ctl RUNTIME DESTINATION ${CMAKE_INSTALL_BINDIR} BUNDLE DESTINATION .)
if(UNIX AND NOT APPLE)
  install(FILES k2ctl-tray.desktop k2ctl-cost.desktop DESTINATION ${CMAKE_INSTALL_DATADIR}/applications)
  foreach(sz 32 48 64 128 256 512)
    install(FILES "${ASSETS_DIR}/k2ctl-icon-${sz}.png" DESTINATION ${CMAKE_INSTALL_DATADIR}/icons/hicolor/${sz}x${sz}/apps RENAME k2ctl.png)
  endforeach()
endif()
