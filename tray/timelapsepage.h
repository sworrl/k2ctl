#pragma once
#include <QHash>
#include <QImage>
#include <QJsonObject>
#include <QTimer>

#include "page.h"

class QLabel;
class QPushButton;
class QSlider;
class StillView;

// The Timelapse page: the frames k2cam has kept so far (one per layer), looping at 6 fps with
// a hold on the newest, a scrubber, and "save frame as image".
class TimelapsePage : public Page {
    Q_OBJECT
public:
    explicit TimelapsePage(TrayApp *app, QWidget *parent = nullptr);
    void setActive(bool on) override;
    void refresh() override;

private:
    void pollFrames();
    void fetchNext();
    void showFrame(int i);
    void tick();
    void updateInfo();
    StillView *m_view;
    QSlider *m_scrub;
    QLabel *m_info, *m_count, *m_banner;
    QPushButton *m_play, *m_latest, *m_save;
    QTimer m_poll, m_tick;
    QJsonObject m_meta;
    QString m_job;
    int m_frames = 0;
    int m_at = 0;
    int m_fetching = -1;
    bool m_fetchBusy = false;
    QHash<int, QImage> m_cache;
    bool m_playing = true;
    bool m_scrubbing = false;
    bool m_unavailable = false;
};
