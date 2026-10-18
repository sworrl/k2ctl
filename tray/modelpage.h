#pragma once
#include <QImage>
#include <QJsonArray>
#include <QPointer>
#include <QTimer>

#include "page.h"

class QComboBox;
class QLabel;
class QNetworkReply;
class QProgressBar;
class QSlider;
class QToolButton;
class QCheckBox;
extern "C" {
#include "../os/screen/src/toolpath.h"
}

// Paints openk2's software rasteriser into a QImage: the toolpath in iso or top view, the
// printed part in the filament colours and the rest as a ghost, the newest extrusion hot.
// A horizontal drag turns the iso view.
class ToolpathView : public QWidget {
    Q_OBJECT
public:
    explicit ToolpathView(QWidget *parent = nullptr);
    ~ToolpathView() override;
    // takes ownership
    void setToolpath(toolpath_t *tp);
    const toolpath_t *toolpath() const { return m_tp; }
    void setPrinted(quint32 segIndex);
    quint32 printed() const { return m_printed; }
    void setTop(bool top);
    bool top() const { return m_top; }
    void setAzimuth(double deg);
    double azimuth() const { return m_az; }
    void setOrbit(bool on);
    QSize sizeHint() const override { return QSize(800, 560); }
    QImage snapshot() const { return m_img.copy(); }

protected:
    void paintEvent(QPaintEvent *) override;
    void resizeEvent(QResizeEvent *) override;
    void mousePressEvent(QMouseEvent *) override;
    void mouseMoveEvent(QMouseEvent *) override;

private:
    void render();
    toolpath_t *m_tp = nullptr;
    quint32 m_printed = 0;
    bool m_top = false;
    double m_az = 45;
    QImage m_img;
    bool m_dirty = true;
    QTimer m_orbit;
    QPoint m_drag;
    double m_dragAz = 45;
};

// The Model page: the live toolpath of the file being printed, progress by file position
// (job.file_progress); when nothing prints, any file on the printer can be previewed.
class ModelPage : public Page {
    Q_OBJECT
public:
    explicit ModelPage(TrayApp *app, QWidget *parent = nullptr);
    ~ModelPage() override;
    void setActive(bool on) override;
    void refresh() override;

private:
    void applyStatus();
    void load(const QString &file);
    void parsed(toolpath_t *tp, const QString &file);
    void updateInfo();
    void fetchFiles();
    ToolpathView *m_view;
    QLabel *m_info, *m_file, *m_note;
    QProgressBar *m_loading;
    QComboBox *m_files;
    QToolButton *m_iso, *m_topB;
    QCheckBox *m_orbit;
    QString m_loaded, m_loadingFile;
    QPointer<QNetworkReply> m_reply;
    QJsonArray m_fileList;
    bool m_previewing = false;
};
