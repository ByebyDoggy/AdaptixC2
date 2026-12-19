#ifndef ADAPTIXCLIENT_UPDATECHECKER_H
#define ADAPTIXCLIENT_UPDATECHECKER_H

#include <main.h>
#include <QObject>

class QNetworkAccessManager;
class QNetworkReply;

class UpdateChecker : public QObject {
    QNetworkAccessManager* networkManager = nullptr;
    QWidget*               parentWidget   = nullptr;

    void onFinished(QNetworkReply* reply);
    void downloadAndUpdate(const QString& url, const QString& sha256);

public:
    explicit UpdateChecker(QObject* parent = nullptr);

    // Fire-and-forget: fetch client-version.json and, if a newer build exists,
    // show a dialog that opens the download URL. Never blocks the UI thread.
    static void StartCheck(QWidget* parentWidget);
};

#endif // ADAPTIXCLIENT_UPDATECHECKER_H
